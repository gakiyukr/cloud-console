package oci

import (
	"context"
	"errors"
	"testing"
)

func TestListAllPagesAndContextCancel(t *testing.T) {
	pages := []string{"", "p2", "p3"}
	var calls int
	got, err := listAll(context.Background(), func(page *string) ([]int, *string, error) {
		idx := calls
		calls++
		items := []int{idx}
		if idx+1 < len(pages) {
			return items, &pages[idx+1], nil
		}
		return items, nil, nil
	})
	if err != nil || len(got) != 3 || got[0] != 0 || got[2] != 2 || calls != 3 {
		t.Fatalf("listAll: %v %+v calls=%d", err, got, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := listAll(ctx, func(*string) ([]int, *string, error) { return nil, nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("應尊重 ctx 取消: %v", err)
	}
	// OpcNextPage 始終非空時，於上限停止而非無限迴圈。
	next := "loop"
	_, err = listAll(context.Background(), func(*string) ([]int, *string, error) { return nil, &next, nil })
	if err == nil {
		t.Fatal("應在高於上限時中止")
	}
}
