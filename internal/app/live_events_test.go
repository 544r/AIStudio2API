package app

import (
	"context"
	"testing"

	"github.com/Mag1cFall/AIStudio2API/internal/api"
)

// TestActivateSubscriberKeepsLogsDuringSnapshot 验证快照生成期间产生的日志不会在订阅激活时丢失或重复
func TestActivateSubscriberKeepsLogsDuringSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := newRequestRegistry(ctx)
	registry.recordLog(api.AdminLog{Message: "before-1"})
	registry.recordLog(api.AdminLog{Message: "before-2"})

	subscriber := registry.subscribe(ctx)
	// 模拟在订阅后、activate 前新到一条日志进入缓冲队列
	registry.recordLog(api.AdminLog{Message: "during-snapshot"})

	events := registry.activateSubscriber(subscriber, nil, nil)
	seen := map[string]int{}
	for i := 0; i < 3; i++ {
		event, ok := <-events
		if !ok {
			t.Fatalf("event stream closed after %d", i)
		}
		entry := event.Data.(api.AdminLog)
		seen[entry.Message]++
	}
	if seen["before-1"] != 1 || seen["before-2"] != 1 || seen["during-snapshot"] != 1 {
		t.Fatalf("seen=%v", seen)
	}
}
