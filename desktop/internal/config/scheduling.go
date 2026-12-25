package config

import (
	"fmt"
)

func NormalizeStrategy(strategy string, weighted bool) (string, error) {
	if strategy == "" {
		if weighted {
			return "weighted", nil
		}
		return "round-robin", nil
	}
	switch strategy {
	case "round-robin", "weighted", "adaptive-throughput", "elastic-throughput", "latency-first":
		return strategy, nil
	}
	return "", fmt.Errorf("未知调度策略：%s", strategy)
}

func EffectiveStrategy(settings Profile) string {
	strategy, _ := NormalizeStrategy(settings.Strategy, settings.Weighted)
	return strategy
}
