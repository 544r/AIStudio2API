package aistudio

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"
)

// switchAfterPool 创建三个就绪账户并按每 N 条换号策略配置账户池
func switchAfterPool(turns int) (*AccountPool, AccountSelection) {
	model := Model{ID: "gemini", Methods: []string{"generateContent"}, Capabilities: map[string]bool{"chat_model": true}}
	accounts := []*Account{
		{ID: "a@example.com", Config: AccountConfig{Enabled: true}, State: AccountReady, Models: []Model{model}, modelAccessGeneration: 1},
		{ID: "b@example.com", Config: AccountConfig{Enabled: true}, State: AccountReady, Models: []Model{model}, modelAccessGeneration: 1},
		{ID: "c@example.com", Config: AccountConfig{Enabled: true}, State: AccountReady, Models: []Model{model}, modelAccessGeneration: 1},
	}
	pool := NewAccountPool(accounts, 1)
	pool.SetUpstreamChannels([]Channel{ChannelPlayground})
	pool.SetRoutingStrategy("switch-after")
	pool.SetRoutingSwitchTurns(turns)
	return pool, AccountSelection{ModelID: "gemini", Method: "generateContent"}
}

// pickSwitchAfter 取得账户租约并直接归还（不调用任何成功回调），模拟任意结果的生成请求
func pickSwitchAfter(t *testing.T, pool *AccountPool, selection AccountSelection) string {
	t.Helper()
	lease, _, err := pool.TryAcquireFor(context.Background(), selection)
	if err != nil || lease == nil {
		t.Fatalf("lease=%v err=%v", lease, err)
	}
	accountID := lease.Account().ID
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
	return accountID
}

// TestSwitchAfterTurnsCyclesAccounts 验证同一模型每分配 N 条后换到下一个账户并循环
func TestSwitchAfterTurnsCyclesAccounts(t *testing.T) {
	pool, selection := switchAfterPool(2)
	var picks []string
	for range 7 {
		picks = append(picks, pickSwitchAfter(t, pool, selection))
	}
	want := []string{"a@example.com", "a@example.com", "b@example.com", "b@example.com", "c@example.com", "c@example.com", "a@example.com"}
	if !reflect.DeepEqual(picks, want) {
		t.Fatalf("picks=%v want=%v", picks, want)
	}
}

// TestSwitchAfterUsesAccountOrder 验证换号顺序遵循 ACCOUNT_ORDER
func TestSwitchAfterUsesAccountOrder(t *testing.T) {
	pool, selection := switchAfterPool(2)
	pool.SetAccountOrder([]string{"c@example.com", "a@example.com", "b@example.com"})
	var picks []string
	for range 7 {
		picks = append(picks, pickSwitchAfter(t, pool, selection))
	}
	want := []string{"c@example.com", "c@example.com", "a@example.com", "a@example.com", "b@example.com", "b@example.com", "c@example.com"}
	if !reflect.DeepEqual(picks, want) {
		t.Fatalf("picks=%v want=%v", picks, want)
	}
}

// TestSwitchAfterCountsEveryAssignment 验证失败、超时、取消与上游未返回的尝试同样计入 N 条换号
func TestSwitchAfterCountsEveryAssignment(t *testing.T) {
	pool, selection := switchAfterPool(3)
	var picks []string
	for range 6 {
		picks = append(picks, pickSwitchAfter(t, pool, selection))
	}
	want := []string{"a@example.com", "a@example.com", "a@example.com", "b@example.com", "b@example.com", "b@example.com"}
	if !reflect.DeepEqual(picks, want) {
		t.Fatalf("picks=%v want=%v", picks, want)
	}
}

// TestSwitchAfterSurvivesFailures 验证 N=1 时每次都换号，不依赖任何成功回调
func TestSwitchAfterSurvivesFailures(t *testing.T) {
	pool, selection := switchAfterPool(1)
	var picks []string
	for range 6 {
		picks = append(picks, pickSwitchAfter(t, pool, selection))
	}
	want := []string{"a@example.com", "b@example.com", "c@example.com", "a@example.com", "b@example.com", "c@example.com"}
	if !reflect.DeepEqual(picks, want) {
		t.Fatalf("picks=%v want=%v", picks, want)
	}
}

// TestOverloadCooldown 验证 503 被识别为服务过载额度冷却，带 RetryDelay 时冷却时长不短于 RetryDelay
func TestOverloadCooldown(t *testing.T) {
	now := time.Now()
	err := &RPCError{Method: "GenerateContent", StatusCode: http.StatusServiceUnavailable, Message: "Service Unavailable"}
	cooldown, ok := OverloadCooldown(err, now)
	if !ok || cooldown.Kind != OverloadKind || !cooldown.Escalate || !cooldown.Until.Equal(now.Add(time.Minute)) {
		t.Fatalf("cooldown=%+v ok=%v", cooldown, ok)
	}
	if _, quota := QuotaCooldownForError(err, now); !quota {
		t.Fatal("503 must be treated as quota/overload cooldown")
	}
	rpcErr := &RPCError{Method: "GenerateContent", StatusCode: http.StatusServiceUnavailable, RetryDelay: 3 * time.Minute}
	cooldown, ok = OverloadCooldown(rpcErr, now)
	if !ok || cooldown.MinBackoff != 3*time.Minute {
		t.Fatalf("with RetryDelay cooldown=%+v ok=%v", cooldown, ok)
	}
	if _, ok := OverloadCooldown(&RPCError{StatusCode: http.StatusTooManyRequests}, now); ok {
		t.Fatal("429 must not be overload")
	}
}

// TestSwitchAfterInterleavedModels 验证多模型交替请求时各自独立计数，不会互相覆盖轮换账户
func TestSwitchAfterInterleavedModels(t *testing.T) {
	pool, selA := switchAfterPool(2)
	modelB := Model{ID: "gemini-b", Methods: []string{"generateContent"}, Capabilities: map[string]bool{"chat_model": true}}
	for _, account := range pool.accounts {
		account.Models = append(account.Models, modelB)
	}
	selB := AccountSelection{ModelID: "gemini-b", Method: "generateContent"}
	order := []string{"a", "b", "a", "b", "a", "b"}
	got := make([]string, 0, len(order))
	for _, which := range order {
		if which == "a" {
			got = append(got, pickSwitchAfter(t, pool, selA))
		} else {
			got = append(got, pickSwitchAfter(t, pool, selB))
		}
	}
	want := []string{"a@example.com", "a@example.com", "a@example.com", "a@example.com", "b@example.com", "b@example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("interleaved=%v want=%v", got, want)
	}
}
