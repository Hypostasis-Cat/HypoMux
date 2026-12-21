//go:build !windows

package update

import "errors"

func verifyDownloadedInstallerAuthenticity(string) error {
	return errors.New("当前平台不支持 Windows Authenticode 验证")
}
