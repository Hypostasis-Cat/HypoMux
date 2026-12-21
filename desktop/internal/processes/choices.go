package processes

// RunningProcess is a process choice shown by the routing rule picker. Icon is
// an optional PNG data URL; an empty value tells the frontend to use the shared
// fallback icon for inaccessible executables and Windows' generic app icon.
type Choice struct {
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
}
