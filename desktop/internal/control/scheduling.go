package control

import "slices"

var schedulingStrategies = []string{"round-robin", "weighted", "latency-first", "adaptive-throughput", "elastic-throughput"}

func ValidSchedulingStrategy(strategy string) bool {
	return slices.Contains(schedulingStrategies, strategy)
}

func SchedulingStrategies() []string {
	return slices.Clone(schedulingStrategies)
}
