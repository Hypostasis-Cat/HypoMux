//go:build !windows

package services

import "github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"

func readNICCounters(AdapterView) observe.NICCounters { return observe.NICCounters{} }
