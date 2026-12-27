//go:build !windows

package identity

import "os"

func saveKey(path string, data []byte) error             { return os.WriteFile(path, data, 0600) }
func loadKey(root *os.Root, path string) ([]byte, error) { return readIdentity(root, path, true) }
