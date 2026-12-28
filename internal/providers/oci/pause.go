package oci

import (
	"context"
	"time"
)

// pauseContext 等待指定時間，但可被 ctx 取消中斷（取代無視取消的 time.Sleep）。
func pauseContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
