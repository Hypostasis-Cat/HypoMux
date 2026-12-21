package routing

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
)

func Links(adapters []adapters.View) []networkplan.Link {
	links := make([]networkplan.Link, 0, len(adapters))
	for _, a := range adapters {
		links = append(links, networkplan.Link{ID: a.ID, Name: a.Name, Kind: a.Kind, Ready: a.Operational, Member: a.Selected, Allowed: a.Allowed})
	}
	return links
}

func AvailableOutbounds(adapters []adapters.View) map[string]struct{} {
	available := map[string]struct{}{networkplan.Aggregation: {}, networkplan.Direct: {}, OutboundReject: {}}
	for target := range networkplan.Targets(Links(adapters)) {
		available[target] = struct{}{}
	}
	return available
}
