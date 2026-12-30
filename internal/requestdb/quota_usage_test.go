package requestdb

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/api"
)

// TestQuotaUsageCountsEveryAccountAttempt 验证换号请求把每个实际被尝试的账号都记入消耗，并区分 429/503/成功
func TestQuotaUsageCountsEveryAccountAttempt(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "req.db"), func(string, string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	// 请求 1：accountA 返回 503，换到 accountB 成功
	store.Record(Row{
		ID: "r1", Time: now, Model: "gemini-4-argon", Account: "accountB", Status: 200, State: "completed",
		InputTokens: 100, ReplyTokens: 20, TotalTokens: 120,
		Attempts: []api.RequestAttempt{{Account: "accountA", Channel: "playground", Status: 503, Error: "503 Service Unavailable"}},
	})
	// 请求 2：accountA 返回 429 后失败
	store.Record(Row{
		ID: "r2", Time: now.Add(time.Minute), Model: "gemini-4-argon", Account: "accountA", Status: 429, State: "failed",
		Attempts: []api.RequestAttempt{},
	})
	// 等异步批量写入落盘
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		report, err := store.QuotaUsage(context.Background(), api.QuotaUsageQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour), Page: 1, PageSize: 50})
		if err == nil && report.TotalRecords == 3 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	report, err := store.QuotaUsage(context.Background(), api.QuotaUsageQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour), Page: 1, PageSize: 50})
	if err != nil {
		t.Fatal(err)
	}
	var accA, accB *api.QuotaAccountUsage
	for i := range report.Accounts {
		if report.Accounts[i].Account == "accountA" {
			accA = &report.Accounts[i]
		}
		if report.Accounts[i].Account == "accountB" {
			accB = &report.Accounts[i]
		}
	}
	if accA == nil || accA.Totals.Attempts != 2 || accA.Totals.Failed503 != 1 || accA.Totals.Failed429 != 1 {
		t.Fatalf("accountA totals=%+v", accA)
	}
	if accB == nil || accB.Totals.Attempts != 1 || accB.Totals.Succeeded != 1 || accB.Totals.TotalTokens != 120 {
		t.Fatalf("accountB totals=%+v", accB)
	}
	if report.TotalRecords != 3 || len(report.Records) != 3 {
		t.Fatalf("totalRecords=%d records=%d", report.TotalRecords, len(report.Records))
	}
	_ = http.StatusOK
}
