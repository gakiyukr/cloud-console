// 備份鎖（Windows 開發機）：以 O_EXCL 建立鎖檔提供跨行程互斥；
// 生產環境為 Linux，走 lock_unix.go 的 flock。
//go:build windows

package s3backup

import (
	"os"
	"path/filepath"
	"time"
)

// acquireLock 以 O_CREATE|O_EXCL 建立鎖檔；已存在且未陳舊時回傳 (nil, false, nil)。
func acquireLock(appDir string) (*os.File, bool, error) {
	path := filepath.Join(appDir, LockName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, err
	}
	if info, err := os.Stat(path); err == nil {
		if time.Since(info.ModTime()) < 30*time.Minute {
			return nil, false, nil
		}
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, false, nil
	}
	_, _ = f.WriteString(time.Now().UTC().Format(time.RFC3339) + "\n")
	return f, true, nil
}

// releaseLock 關閉並移除鎖檔（Windows 無 flock，須刪除檔案釋放互斥）。
func releaseLock(f *os.File) {
	if f != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}
}
