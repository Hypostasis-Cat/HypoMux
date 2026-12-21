//go:build !windows

package rulepublish

import "os"

func renameRuleSetFile(temporary, path string) error {
	return os.Rename(temporary, path)
}
