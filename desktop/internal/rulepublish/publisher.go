package rulepublish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

// Publisher serializes the watched files of one profile. Download, parsing
// and device enumeration take place before entering a publication. The
// supplied commit must reject a changed profile revision.
type Publisher struct {
	proxies   *ProxySession
	cache     sourceCache
	plan      planReceipt
	mu        sync.RWMutex
	directory string
	replace   func(string, []byte, os.FileMode) error
}

func New(profileDir string, replace func(string, []byte, os.FileMode) error) *Publisher {
	if replace == nil {
		replace = ReplaceFile
	}
	return &Publisher{directory: filepath.Join(profileDir, "runtime", "rule-sets"), replace: replace}
}

func (p *Publisher) Directory() string    { return p.directory }
func (p *Publisher) ManifestPath() string { return filepath.Join(p.directory, routing.ManifestName) }

// WritePlan holds one publication lease across source loading, compilation
// and the final replacement. A concurrent edit invalidates the start before
// it can overwrite a more recent watch file or remove a retained source.
func (p *Publisher) WritePlan(rules []routing.Rule, sets []routing.RuleSet, outbounds []string, policy string, validate func() error) (routing.Plan, error) {
	return p.WritePinnedPlan(rules, sets, outbounds, policy, validate, "")
}

func (p *Publisher) planChanged(want string) bool {
	if want == "" {
		return false
	}
	_, got := mpcatalog.Snapshot(filepath.Dir(filepath.Dir(p.directory)), nil)
	return got != want
}

func (p *Publisher) WritePinnedPlan(rules []routing.Rule, sets []routing.RuleSet, outbounds []string, policy string, validate func() error, digest string, proxies ...routing.ProxyServer) (routing.Plan, error) {
	return p.WriteSession(rules, sets, outbounds, policy, validate, digest, proxies, nil)
}

// A session owns its loopback listener and the credentials used by the
// running TUN. Prepare must be side-effect free until its receipt is applied.
type ProxySession struct {
	Context        context.Context
	ID             string
	DefaultProxy   string
	Initial        map[string]string
	Prepare        func([]routing.Rule, []routing.ProxyServer) (slots map[string]string, apply func(), err error)
	CheckProcesses func([]routing.Rule) error
}

func (p *Publisher) WriteSession(rules []routing.Rule, sets []routing.RuleSet, outbounds []string, policy string, validate func() error, digest string, proxies []routing.ProxyServer, session *ProxySession) (routing.Plan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.planChanged(digest) {
		return routing.Plan{}, errors.New("多路径配对文件在启动期间已变更，请重新启动 TUN")
	}
	if validate != nil {
		if err := validate(); err != nil {
			return routing.Plan{}, err
		}
	}
	live, payloads, err := p.loadSources(sets, nil, nil)
	if err != nil {
		return routing.Plan{}, err
	}
	usesFakeIP := routing.NeedsFakeIP(policy, rules, live)
	var id, defaultProxy string
	var slots map[string]string
	if session != nil {
		id, slots, defaultProxy = session.ID, session.Initial, session.DefaultProxy
	}
	plan, files, err := routing.CompileSession(p.directory, rules, live, payloads, outbounds, usesFakeIP, nil, digest, proxies, id, slots, defaultProxy)
	if err != nil {
		return routing.Plan{}, err
	}
	if validate != nil {
		if err := validate(); err != nil {
			return routing.Plan{}, err
		}
	}
	if err := os.MkdirAll(p.directory, 0700); err != nil {
		return routing.Plan{}, fmt.Errorf("创建 sing-box 规则集目录失败：%w", err)
	}
	rollback, err := PublishFiles(files, p.replace)
	if err != nil {
		return routing.Plan{}, err
	}
	if validate != nil {
		if err := validate(); err != nil {
			return routing.Plan{}, errors.Join(err, rollback())
		}
	}
	p.plan = planReceipt{}
	if len(live) > 0 {
		if manifest, err := p.readManifest(); err == nil {
			p.plan = receipt(planKey(rules, live, manifest), files, live)
		}
	}
	p.proxies = session
	if session != nil {
		context.AfterFunc(session.Context, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.proxies == session {
				p.proxies = nil
			}
		})
	}
	cleanupOrphanExternalRuleSets(p.directory, sets)
	return plan, nil
}

// Commit snapshots every changed file before the first replacement. Even
// when no TUN manifest exists a new source belongs to the same transaction.
// No acknowledgement of runtime adoption is implied by publication.
func (p *Publisher) Commit(rules []routing.Rule, sets []routing.RuleSet, source *Source, validate, commit func() error, proxies ...routing.ProxyServer) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := validate(); err != nil {
		return false, err
	}
	var files []routing.File
	var verified routing.Sources
	var nextPlan planReceipt
	if source != nil {
		if source.Set.PendingDownload || !slices.Contains(sets, source.Set) {
			return false, errors.New("订阅缓存与当前配置不一致")
		}
		path := routing.SourcePath(p.directory, source.Set)
		if source.NotModified {
			if err := p.checkSource(source.Set); err != nil {
				return false, fmt.Errorf("订阅未修改，但本地缓存不可用：%w", err)
			}
		} else {
			items, err := decodeSource(source.Set, source.Data)
			if err != nil {
				return false, err
			}
			p.cache.add(source.Set.ContentSHA256, len(source.Data), items)
			files = append(files, routing.File{Path: path, Data: source.Data, Mode: 0600})
			verified = routing.Sources{source.Set.ID: items}
		}
	}
	manifest, err := p.readManifest()
	var apply func()
	proxyDigest := routing.ProxyDigest(routing.ProxyBindings(rules, manifest.DefaultProxy), proxies)
	changed := manifest.ProxyDigest != proxyDigest
	session := p.proxies
	canUpdate := session != nil && session.ID == manifest.ProxySession && session.Context.Err() == nil
	// An ordinary process edit leaves the proxy digest unchanged. Check
	// against the listener names pinned at launch even if now offline.
	// A proxy edit instead validates its new bindings in Prepare.
	if err == nil && !changed && canUpdate && session.CheckProcesses != nil {
		if err := session.CheckProcesses(rules); err != nil {
			return false, err
		}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, fmt.Errorf("读取 sing-box 规则集清单失败：%w", err)
	case (changed && !canUpdate) || routing.RemoteChanged(rules, manifest) || p.planChanged(manifest.PlanDigest):
		// Store the next profile and any source update, keeping all watched
		// files from this session together until a complete TUN restart.
	default:
		// Per-rule DNS overrides live in the pinned main configuration. Keep
		// the whole watched-file group for the next TUN start so a simultaneous
		// egress change cannot run with stale DNS settings.
		if routing.RuleDNSChanged(rules, manifest) {
			break
		}
		// Validate the receipt before loading decoded payloads. Large sources
		// can be evicted from memory even while their plan is still current.
		if !changed && p.canReusePlan(rules, sets, manifest, source) {
			nextPlan = p.plan
			break
		}
		live, payloads, err := p.loadSources(sets, &manifest, verified)
		if err != nil {
			// Staging only a verified repair makes multi-source recovery
			// possible. Keep every running route intact until the last repair.
			if source != nil && source.Repair && !source.NotModified {
				break
			}
			return false, err
		}
		if changed {
			slots, adopt, err := session.Prepare(rules, proxies)
			if err != nil {
				return false, err
			}
			// Changed physical bindings, new process pins and an exhausted
			// slot pool require a fresh TUN. Keep all watched files intact.
			if adopt == nil {
				break
			}
			manifest.ProxySlots, manifest.ProxyDigest = slots, proxyDigest
			if restart, _ := routing.RestartRequirement(rules, live, manifest, proxies...); restart {
				break
			}
			next, err := json.MarshalIndent(manifest, "", "  ")
			if err != nil {
				return false, err
			}
			files = append(files, routing.File{Path: p.ManifestPath(), Data: append(next, '\n'), Mode: 0600})
			apply = adopt
		}
		key := planKey(rules, live, manifest)
		if !changed && source != nil && !source.NotModified && p.plan.canPatch(rules, live, manifest, source.Set.ID) {
			delta, err := routing.CompileSourceChange(p.directory, rules, live, payloads, manifest, source.Set.ID)
			if err != nil {
				return false, err
			}
			files = append(files, delta...)
			nextPlan = p.plan.patched(key, delta, live)
			break
		}
		_, watched, err := routing.Compile(p.directory, rules, live, payloads, manifest.Outbounds, manifest.UsesFakeIP, &manifest)
		if err != nil {
			return false, err
		}
		if len(live) > 0 {
			nextPlan = receipt(key, watched, live)
		}
		files = append(files, watched...)
	}
	if err := validate(); err != nil {
		return false, err
	}
	if len(files) == 0 {
		if err := commit(); err != nil {
			return false, err
		}
		p.plan = nextPlan
		return false, nil
	}
	if err := os.MkdirAll(p.directory, 0700); err != nil {
		return false, err
	}
	published := false
	rollback, err := PublishFiles(files, func(path string, data []byte, mode os.FileMode) error {
		if !strings.HasSuffix(path, ".source.json") {
			published = true
		}
		return p.replace(path, data, mode)
	})
	if err != nil {
		return false, err
	}
	if err := commit(); err != nil {
		return false, errors.Join(err, rollback())
	}
	p.plan = nextPlan
	if apply != nil {
		apply()
	}
	return published, nil
}

func (p *Publisher) RestartRequirement(rules []routing.Rule, sets []routing.RuleSet, proxies ...routing.ProxyServer) (bool, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	manifest, err := p.readManifest()
	if errors.Is(err, os.ErrNotExist) {
		return false, ""
	}
	if err != nil {
		return true, "manifest_unavailable"
	}
	if p.planChanged(manifest.PlanDigest) {
		return true, "remote_exit"
	}
	live := Live(p.directory, sets)
	if restart, reason := routing.RestartRequirement(rules, live, manifest, proxies...); restart {
		return true, reason
	}
	// A removal is hot only after the old payload has actually been emptied.
	declared := routing.Declarations(live)
	for _, old := range manifest.ExternalSets {
		if slices.ContainsFunc(declared, func(d routing.Declaration) bool { return d.Tag == old.Tag }) {
			continue
		}
		path := routing.RetiredPath(p.directory, old.Tag)
		if path == "" || !sameFileContent(path, routing.Digest(routing.EmptyPayload())) {
			return true, "external_ruleset_changed"
		}
	}
	return false, ""
}

type ruleSetFileSnapshot struct {
	Path    string
	Data    []byte
	Mode    os.FileMode
	Existed bool
}

// readManifest accepts every version written by an older release.
// Unknown-newer or unreadable manifests are rejected: the caller then behaves as
// if nothing is declared, which is the safe direction for references.
func (p *Publisher) readManifest() (routing.Manifest, error) {
	data, err := os.ReadFile(p.ManifestPath())
	if err != nil {
		return routing.Manifest{}, err
	}
	var manifest routing.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return routing.Manifest{}, errors.New("sing-box 规则集清单无效")
	}
	if manifest.Version < 1 || manifest.Version > routing.ManifestVersion {
		return routing.Manifest{}, errors.New("sing-box 规则集清单无效")
	}
	return manifest, nil
}

// cleanupOrphanExternalRuleSets removes ingested payloads and watched files of
// sets the configuration no longer lists. Retention is based on the complete
// configured list — disabled sets keep their cached payload so re-enabling and
// a conditional not-modified refetch still work. It only runs while writing a
// fresh manifest, i.e. before an engine start republishes the configuration,
// so a running sing-box never loses a file it is still watching.
func cleanupOrphanExternalRuleSets(directory string, sets []routing.RuleSet) {
	keep := make(map[string]struct{}, len(sets)*2)
	seen := make(map[string]struct{}, len(sets))
	for _, set := range sets {
		if _, exists := seen[set.ID]; exists {
			continue
		}
		seen[set.ID] = struct{}{}
		_, path := routing.BindingPath(directory, set)
		keep[path] = struct{}{}
		keep[routing.SourcePath(directory, set)] = struct{}{}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		suffix, ok := strings.CutPrefix(name, "ext-")
		if !ok || !strings.HasSuffix(suffix, ".json") {
			continue
		}
		suffix = strings.TrimSuffix(strings.TrimSuffix(suffix, ".json"), ".source")
		if len(suffix) != 16 || strings.Trim(suffix, "0123456789abcdef") != "" {
			continue
		}
		if _, ok := keep[filepath.Join(directory, name)]; ok {
			continue
		}
		_ = os.Remove(filepath.Join(directory, name))
	}
}

func PublishFiles(
	files []routing.File,
	replace func(string, []byte, os.FileMode) error,
) (func() error, error) {
	changed := make([]routing.File, 0, len(files))
	snapshots := make([]ruleSetFileSnapshot, 0, len(files))
	for _, file := range files {
		snapshot := ruleSetFileSnapshot{Path: file.Path, Mode: file.Mode}
		data, err := os.ReadFile(file.Path)
		if err == nil {
			if bytes.Equal(data, file.Data) {
				continue
			}
			snapshot.Data = data
			snapshot.Existed = true
			if info, statErr := os.Stat(file.Path); statErr == nil {
				snapshot.Mode = info.Mode().Perm()
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("读取现有 sing-box 规则集失败：%w", err)
		}
		changed = append(changed, file)
		snapshots = append(snapshots, snapshot)
	}

	for index, file := range changed {
		if err := replace(file.Path, file.Data, file.Mode); err != nil {
			if rollbackErr := rollbackSnapshots(snapshots[:index]); rollbackErr != nil {
				return nil, fmt.Errorf("更新 sing-box 规则集 %s 失败：%w；回滚失败：%v", filepath.Base(file.Path), err, rollbackErr)
			}
			return nil, fmt.Errorf("更新 sing-box 规则集 %s 失败：%w", filepath.Base(file.Path), err)
		}
	}
	return func() error { return rollbackSnapshots(snapshots) }, nil
}

func rollbackSnapshots(snapshots []ruleSetFileSnapshot) error {
	var failures []error
	for index := len(snapshots) - 1; index >= 0; index-- {
		snapshot := snapshots[index]
		var err error
		if snapshot.Existed {
			err = ReplaceFile(snapshot.Path, snapshot.Data, snapshot.Mode)
		} else {
			err = os.Remove(snapshot.Path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("恢复 %s 失败：%w", filepath.Base(snapshot.Path), err))
		}
	}
	return errors.Join(failures...)
}

func ReplaceFile(path string, data []byte, mode os.FileMode) error {
	return storage.WriteFileWithRename(path, data, mode, renameRuleSetFile)
}
