//go:build !windows

package httpapi

import (
	"os"
	"syscall"
)

// requestProcessRestart 讓 main 的 signal handler 走正常關閉流程，
// systemd 的 Restart=always 會再以新執行檔啟動。
func requestProcessRestart() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
}
