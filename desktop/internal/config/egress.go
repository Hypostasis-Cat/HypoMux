package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func (s *Store) SetEgressAllowed(id string, allow bool, available []adapters.View) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	next := Clone(s.settings)
	exists := slices.ContainsFunc(available, func(a adapters.View) bool { return a.ID == id && a.Operational })
	if id == "" || (allow && !exists) {
		return fmt.Errorf("网卡当前不可用，请刷新网卡列表")
	}
	if slices.Contains(AllowedExits(next), id) == allow {
		return nil
	}
	if allow {
		next.AllowedAdapterIDs = append(next.AllowedAdapterIDs, id)
	} else {
		if slices.Contains(next.SelectedAdapterIDs, id) && exists {
			return fmt.Errorf("请先将这张网卡移出聚合，再取消出口权限")
		}
		if err := CheckRevocation(next, id, available); err != nil {
			return err
		}
		remove := func(v string) bool { return v == id }
		next.AllowedAdapterIDs = slices.DeleteFunc(next.AllowedAdapterIDs, remove)
		// The explicit 'forget' action also works when the device is unplugged.
		next.SelectedAdapterIDs = slices.DeleteFunc(next.SelectedAdapterIDs, remove)
		if !exists {
			delete(next.AdapterWeights, id)
		}
	}
	return s.commitLocked(next)
}

func CheckRevocation(settings Profile, id string, available []adapters.View) error {
	links := routing.Links(available)
	before := networkplan.Targets(links)
	for i := range links {
		if links[i].ID == id {
			links[i].Member = false
			links[i].Allowed = false
		}
	}
	after := networkplan.Targets(links)
	var dependent []string
	for _, ref := range ExitReferences(settings) {
		// Unrelated, already offline links must not prevent the user from
		// revoking an unused link. Direct references also count when offline.
		if ref.Target == "nic_"+id || (slices.Contains(before[ref.Target], id) && len(after[ref.Target]) == 0) {
			dependent = append(dependent, ref.Label)
		}
	}
	if len(dependent) > 0 {
		if len(dependent) > 5 {
			dependent = append(dependent[:5], fmt.Sprintf("另有 %d 项", len(dependent)-5))
		}
		return fmt.Errorf("请先更改这些项目的出口：%s", strings.Join(dependent, "、"))
	}
	return nil
}
