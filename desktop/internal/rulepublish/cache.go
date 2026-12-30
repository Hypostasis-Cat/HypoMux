package rulepublish

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Cache immutable decoded values by verified content, never by a URL or ID.
// Check bytes on disk even on a hit. This also handles in-place writes with
// preserved timestamps and restores made by an earlier application version.
const decodedBudget = 32 << 20

type decodedSource struct {
	digest string
	weight int
	rules  []routing.SourceRule
}
type sourceCache struct {
	mu      sync.Mutex
	entries []decodedSource // most recent last
	weight  int
}

func (c *sourceCache) get(key string) []routing.SourceRule {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, entry := range c.entries {
		if key == entry.digest {
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = entry
			return entry.rules
		}
	}
	return nil
}
func (c *sourceCache) add(key string, size int, rules []routing.SourceRule) {
	if key == "" {
		return
	}
	for _, rule := range rules {
		size += 128
		for _, values := range rule {
			size += 16 * len(values)
		}
	}
	if size > decodedBudget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if e.digest == key {
			return
		}
	}
	for len(c.entries) >= routing.RuleSetMaxCount || c.weight+size > decodedBudget {
		c.weight -= c.entries[0].weight
		c.entries[0] = decodedSource{}
		c.entries = c.entries[1:]
	}
	c.entries = append(c.entries, decodedSource{key, size, rules})
	c.weight += size
}

var hashBuffers = sync.Pool{New: func() any { return new([64 << 10]byte) }}

func sameFileContent(path, digest string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := hashBuffers.Get().(*[64 << 10]byte)
	defer hashBuffers.Put(buf)
	h := sha256.New()
	_, err = io.CopyBuffer(h, struct{ io.Reader }{f}, buf[:])
	return err == nil && hex.EncodeToString(h.Sum(nil)) == digest
}

// Called with the publisher read or write lease. Returned rules are read-only.
// Only validated payloads are admitted to the shared cache.
func (p *Publisher) readCached(set routing.RuleSet) ([]routing.SourceRule, error) {
	path := routing.SourcePath(p.directory, set)
	if set.ContentSHA256 != "" {
		if hit := p.cache.get(set.ContentSHA256); hit != nil && sameFileContent(path, set.ContentSHA256) {
			return hit, nil
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	items, err := decodeSource(set, data)
	if err == nil {
		p.cache.add(set.ContentSHA256, len(data), items)
	}
	return items, err
}

// A receipt is only installed after both the files and the profile commit.
// Reuse a plan only when all inputs and all watched files still agree.
type planReceipt struct {
	key     string
	outputs map[string]string
	sources map[string]string
}

func planKey(rules []routing.Rule, live []routing.RuleSet, manifest routing.Manifest) string {
	inputs := make([]routing.RuleSet, len(live))
	for i, set := range live {
		if set.ContentSHA256 == "" {
			return ""
		}
		inputs[i] = set.Editable()
		inputs[i].IntervalHours = 0
		inputs[i].ContentSHA256 = set.ContentSHA256
	}
	b, err := json.Marshal([]any{rules, inputs, manifest})
	if err != nil {
		return ""
	}
	return routing.Digest(b)
}
func receipt(key string, files []routing.File, live []routing.RuleSet) planReceipt {
	r := planReceipt{key: key, outputs: make(map[string]string, len(files))}
	r.sources = make(map[string]string, len(live))
	for _, set := range live {
		r.sources[set.ID] = set.ContentSHA256
	}
	for _, f := range files {
		r.outputs[f.Path] = routing.Digest(f.Data)
	}
	return r
}
func (r planReceipt) valid(key string) bool {
	if key == "" || key != r.key {
		return false
	}
	for path, digest := range r.outputs {
		if !sameFileContent(path, digest) {
			return false
		}
	}
	return true
}

// The pending source (200 or 304) was validated under this same write lease.
// All siblings must still match their previously verified bytes.
func (p *Publisher) canReusePlan(rules []routing.Rule, sets []routing.RuleSet, m routing.Manifest, source *Source) bool {
	if p.plan.key == "" {
		return false
	}
	live := p.candidates(sets, &m)
	if !p.plan.valid(planKey(rules, live, m)) {
		return false
	}
	for _, set := range live {
		if source != nil && source.Set.ID == set.ID {
			continue
		}
		if !sameFileContent(routing.SourcePath(p.directory, set), set.ContentSHA256) {
			return false
		}
	}
	return true
}

// Compare against the last committed inputs with just this digest restored.
// This catches edits, removals and concurrent changes to any other source.
func (r planReceipt) canPatch(rules []routing.Rule, live []routing.RuleSet, m routing.Manifest, id string) bool {
	old := r.sources[id]
	if old == "" || m.ProxySession != "" && routing.HasProxy(rules) {
		return false
	}
	prior := slices.Clone(live)
	for i, s := range prior {
		if s.ID == id && s.ContentSHA256 != "" && old != s.ContentSHA256 {
			prior[i].ContentSHA256 = old
			return r.valid(planKey(rules, prior, m))
		}
	}
	return false
}

func (r planReceipt) patched(key string, files []routing.File, live []routing.RuleSet) planReceipt {
	next := receipt(key, files, live)
	outputs := maps.Clone(r.outputs)
	maps.Copy(outputs, next.outputs)
	next.outputs = outputs
	return next
}
