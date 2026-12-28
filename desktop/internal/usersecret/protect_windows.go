//go:build windows

package usersecret

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protect(data, scope []byte, seal bool) ([]byte, error) {
	if len(data) == 0 || len(scope) == 0 {
		return nil, errors.New("empty input")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	entropy := windows.DataBlob{Size: uint32(len(scope)), Data: &scope[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	result := unsafe.Slice(out.Data, int(out.Size))
	defer clear(result)
	return append([]byte(nil), result...), nil
}
