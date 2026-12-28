//go:build !windows

package usersecret

import "errors"

func protect(data, scope []byte, seal bool) ([]byte, error) {
	return nil, errors.New("Windows DPAPI required")
}
