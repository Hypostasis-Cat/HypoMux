//go:build !windows

package tun

import (
	"errors"
	"os"
)

func checkLocalConfigPath(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("expected a local TUN file")
	}
	return nil
}

func stageTrustedConfig(config *Config) (string, func(), error) {
	if config.RequireProtectedConfig {
		return "", nil, errors.New("protected TUN staging requires Windows")
	}
	return config.ConfigPath, func() {}, nil
}

func PrepareTrustedConfigStorage() error { return nil }
