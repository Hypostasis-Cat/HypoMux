package services

type adapterMetadata struct {
	StableID       string
	Alias          string
	Kind           string
	IsTunnel       bool
	Description    string
	Gateway        string
	DNSServers     []string
	Metric         int
	AutoMetric     bool
	IPv6IfIndex    int
	IPv6Gateway    string
	IPv6Metric     int
	IPv6AutoMetric bool
	PreferredIPv6  string
}
