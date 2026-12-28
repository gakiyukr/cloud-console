package guard

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
)

func TestAcquireCycleLockAndTokenRelease(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{Config: filepath.Join(dir, "config.json"), State: filepath.Join(dir, "state.json")}
	lockPath := filepath.Join(dir, "cycle.lock")

	release, ok := acquireCycleLock(paths)
	if !ok {
		t.Fatal("應取得鎖")
	}
	// 第二個 acquire 必須失敗（同 pid 仍存活、鎖未陳舊）。
	if _, ok := acquireCycleLock(paths); ok {
		t.Fatal("重複取得鎖應失敗")
	}
	// 模擬外部行程覆寫鎖檔，原持有者释放時不得誤刪。
	external := "pid=99999999\nnonce=other\n"
	if err := os.WriteFile(lockPath, []byte(external), 0o600); err != nil {
		t.Fatal(err)
	}
	release()
	raw, err := os.ReadFile(lockPath)
	if err != nil || string(raw) != external {
		t.Fatalf("不应删除非自己持有的鎖: %q %v", raw, err)
	}
	// 去除陳舊鎖（pid 不存在且 mtime 超過 4 小時）後可重新取得。
	old := time.Now().Add(-cycleLockStaleAfter - time.Minute)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	release2, ok := acquireCycleLock(paths)
	if !ok {
		t.Fatal("陳舊鎖應被清理並重新取得")
	}
	release2()
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("自己持有的鎖應被釋放: %v", err)
	}
}
