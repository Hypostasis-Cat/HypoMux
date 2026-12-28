// Package usersecret stores upstream credentials under the desktop user's identity.
package usersecret

import (
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func scope(p routing.ProxySpec) []byte {
	return []byte(fmt.Sprintf("HypoMux/proxy/v1/%s/%s/%s/%d/%s", p.ID, p.Protocol, p.Address, p.Port, p.Username))
}

func Seal(p routing.ProxySpec, password string) (string, error) {
	if len(password) < 1 || len(password) > 255 {
		return "", errors.New("请输入 1–255 字节的代理密码")
	}
	data, err := protect([]byte(password), scope(p), true)
	if err != nil {
		return "", errors.New("无法使用当前 Windows 账户保护代理密码")
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func Open(p routing.ProxyServer) (string, error) {
	if p.PasswordBlob == "" && p.Username == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(p.PasswordBlob)
	if err == nil {
		plain, e := protect(data, scope(p.ProxySpec), false)
		if e == nil && len(plain) > 0 && len(plain) <= 255 {
			defer clear(plain)
			return string(plain), nil
		}
	}
	return "", fmt.Errorf("无法读取代理 %s 的密码，请在当前账户下重新输入", p.Name)
}
