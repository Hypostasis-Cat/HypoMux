package startup

import "strings"

const standardUIRelaunchArgument = "--hypomux-standard-ui-relaunch"

// Elevated describes the current process, never a request to elevate.
// Only a verified interactive process may host an administrator session.
type DesktopLaunchSecurity struct {
	Relaunched           bool
	Elevated             bool
	ProxyCompatible      bool
	Blocked              error
	Detail               string
	LegacyTaskRepairNote string
}

// The Agent has already tried the standard desktop. Its UI must inherit
// the same privilege level to talk to it. The marker cannot grant rights.
func (s DesktopLaunchSecurity) WindowArguments() []string {
	args := []string{"--from-agent"}
	if s.Elevated {
		return standardUIRelaunchArguments(args)
	}
	return args
}

func hasStandardUIRelaunchArgument(arguments []string) bool {
	for _, argument := range arguments {
		if IsStandardUIRelaunchArgument(argument) {
			return true
		}
	}
	return false
}

func IsStandardUIRelaunchArgument(argument string) bool {
	return strings.EqualFold(strings.TrimSpace(argument), standardUIRelaunchArgument)
}

func standardUIRelaunchArguments(arguments []string) []string {
	result := make([]string, 0, len(arguments)+1)
	for _, argument := range arguments {
		if IsStandardUIRelaunchArgument(argument) {
			continue
		}
		result = append(result, argument)
	}
	return append(result, standardUIRelaunchArgument)
}

func combineLaunchDetails(values ...string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		if clean := strings.TrimSpace(value); clean != "" {
			parts = append(parts, clean)
		}
	}
	return strings.Join(parts, "; ")
}
