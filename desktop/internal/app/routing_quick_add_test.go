package app

import (
	"reflect"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestCheckedQuickAddPreservesOrderAndRejectsConcurrentWrites(t *testing.T) {
	sets, _ := auditRuleSetService(t)
	routes := NewRouting(sets.settings, sets.adapters, sets.publisher)
	order := []string{"ip", "domain", "process"}
	initial, err := routes.SaveOrdered([]routing.Rule{{MatchType: "process", Value: "existing.exe", Outbound: "direct"}}, order)
	if err != nil {
		t.Fatal(err)
	}
	quickRules := append(append([]routing.Rule(nil), initial.Rules...), routing.Rule{MatchType: "domain", Value: "example.com", Outbound: "aggregation"})
	saved, err := routes.SaveOrderedChecked(quickRules, initial.MatchOrder, initial.Revision)
	if err != nil || !reflect.DeepEqual(saved.MatchOrder, order) {
		t.Fatalf("order=%v error=%v", saved.MatchOrder, err)
	}
	stale := saved
	concurrentRules := append(append([]routing.Rule(nil), saved.Rules...), routing.Rule{MatchType: "process", Value: "AI-added.exe", Outbound: "direct"})
	concurrent, err := routes.SaveOrderedChecked(concurrentRules, order, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := routes.SaveOrderedChecked(stale.Rules, stale.MatchOrder, stale.Revision); err == nil {
		t.Fatal("stale quick add overwrote AI rules")
	}
	current, err := routes.Snapshot()
	if err != nil || !reflect.DeepEqual(current.Rules, concurrent.Rules) || !reflect.DeepEqual(current.MatchOrder, order) {
		t.Fatalf("concurrent write was lost: %+v %v", current, err)
	}
}
