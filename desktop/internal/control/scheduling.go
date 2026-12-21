package control

import "slices"

var schedulingStrategies = []string{"round-robin", "weighted", "latency-first", "adaptive-throughput"}

func ValidSchedulingStrategy(strategy string) bool {
	return slices.Contains(schedulingStrategies, strategy)
}

func SchedulingStrategies() []string {
	return slices.Clone(schedulingStrategies)
}
