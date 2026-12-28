package oci

import (
	"context"
	"fmt"
)

// maxOCIPages 防止分頁迴圈因伺服器異常無限展開。
const maxOCIPages = 100

// listAll 反覆呼叫 OCI List API 直到 OpcNextPage 耗盡，尊重 ctx 取消。
func listAll[T any](ctx context.Context, fetch func(page *string) ([]T, *string, error)) ([]T, error) {
	var out []T
	var page *string
	for range maxOCIPages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		items, next, err := fetch(page)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if next == nil || *next == "" {
			return out, nil
		}
		page = next
	}
	return nil, fmt.Errorf("OCI 分頁超過 %d 頁，已中止以避免無限迴圈", maxOCIPages)
}
