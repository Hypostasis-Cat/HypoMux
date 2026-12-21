package services

import (
	"os"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

func settingsDirectory() string { return storage.Directory() }

func atomicWriteFile(path string, data []byte, permission os.FileMode) error {
	return storage.WriteFile(path, data, permission)
}
