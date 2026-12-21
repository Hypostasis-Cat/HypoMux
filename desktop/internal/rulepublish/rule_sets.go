package rulepublish

import (
	"os"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Live keeps the sets that can take effect right now: enabled and
// with a source payload already published by a successful update. Referencing a
// set whose payload is absent would leave a dangling rule_set tag in the
// configuration sing-box is watching, which is why "never fetched" and "deleted"
// are handled by the same absence check.
func Live(directory string, sets []routing.RuleSet) []routing.RuleSet {
	live := make([]routing.RuleSet, 0, len(sets))
	for _, set := range sets {
		if set.Disabled || set.PendingDownload {
			continue
		}
		if info, err := os.Stat(routing.SourcePath(directory, set)); err != nil || info.IsDir() {
			continue
		}
		live = append(live, set)
	}
	return live
}
