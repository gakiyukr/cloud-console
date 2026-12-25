//go:build windows

package httpapi

import "os"

// Windows 本機開發沒有 systemd；直接結束進程，正式部署不使用此平台。
func requestProcessRestart() {
	if process, err := os.FindProcess(os.Getpid()); err == nil {
		_ = process.Kill()
	}
}
