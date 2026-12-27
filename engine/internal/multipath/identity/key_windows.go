package identity

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Local user scope only. Service and interactive identities are separate;
// do not retry with machine-wide scope or a plaintext key.
func protect(data []byte, encrypt bool) ([]byte, error) {
	if len(data) == 0 || len(data) > 64<<10 {
		return nil, errors.New("invalid device key length")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	raw := unsafe.Slice(out.Data, int(out.Size))
	defer clear(raw)
	return append([]byte(nil), raw...), nil
}

func saveKey(path string, data []byte) error {
	enc, err := protect(data, true)
	if err != nil {
		return err
	}
	return os.WriteFile(path, enc, 0600)
}

func loadKey(root *os.Root, path string) ([]byte, error) {
	data, err := readIdentity(root, path, false)
	if err != nil {
		return nil, err
	}
	return protect(data, false)
}
