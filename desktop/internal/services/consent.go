package services

import (
	"reflect"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// ApprovedPlan is passed only by the Agent. Version and device checks must
// travel together all the way to the serialized operation.
type ApprovedPlan struct {
	config.Revisions
	Adapters AdapterConsent
	// Only a locally completed desktop TUN check can supply this field.
	// Automation instead pins the entire set of eligible exits above.
	preflight *tunStartInspection
}

// AdapterConsent never crosses the pipe. Only pin exits the operation can use.
// Ignore enumeration order and unrelated adapters, but preserve DNS priority.
type AdapterConsent struct {
	exits []AdapterView
}

func PinAdapterConsent(inventory []AdapterView) AdapterConsent {
	var pinned AdapterConsent
	for _, a := range inventory {
		if a.Selected || a.Allowed {
			pinned.exits = append(pinned.exits, a.Clone())
		}
	}
	slices.SortFunc(pinned.exits, func(a, b AdapterView) int { return strings.Compare(a.ID, b.ID) })
	return pinned
}

func (c AdapterConsent) Matches(inventory []AdapterView) bool {
	return reflect.DeepEqual(c.exits, PinAdapterConsent(inventory).exits)
}
