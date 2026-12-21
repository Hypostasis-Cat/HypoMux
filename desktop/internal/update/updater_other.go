//go:build !windows

package update

import "errors"

func RunUpdateHelper([]string) int { return 2 }

func launchInstallerAfterExit(string, int, string, uint32) error {
	return errors.New("当前平台不支持 Windows 安装包更新")
}
