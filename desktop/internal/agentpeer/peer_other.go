//go:build !windows

package agentpeer

import (
	"errors"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

var ErrPlatform = errors.New("本地控制通道仅支持 Windows")

func RoleForImage(string, string) (control.Role, error) { return "", ErrPlatform }
