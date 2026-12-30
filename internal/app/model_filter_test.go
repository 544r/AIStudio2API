package app

import (
	"errors"
	"testing"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
)

// TestModelAllowlistAndHiddenSuffix 验证白名单过滤、白名单外 404 拦截与后台思考档强制优先
func TestModelAllowlistAndHiddenSuffix(t *testing.T) {
	service := &trackedService{}
	if err := service.SetModelCatalogFilter("gemini-4-neon, gemini-4-argon", "gemini-4-neon:gemini-4-neon(xhigh), gemini-4-argon:gemini-4-argon(low)"); err != nil {
		t.Fatal(err)
	}

	// 1. 下发列表只含白名单中的两个，且映射后模型 ID 保持干净不带 (xhigh)
	avail := []aistudio.Model{
		{ID: "gemini-4-neon", Methods: []string{"generateContent"}},
		{ID: "gemini-4-argon", Methods: []string{"generateContent"}},
		{ID: "gemini-3.5-flash-lite", Methods: []string{"generateContent"}},
	}
	visible := service.filterPublicModels(service.withAliases(avail))
	if len(visible) != 2 {
		t.Fatalf("visible=%d want 2", len(visible))
	}
	ids := map[string]bool{}
	for _, m := range visible {
		ids[m.ID] = true
	}
	if !ids["gemini-4-neon"] || !ids["gemini-4-argon"] {
		t.Fatalf("ids=%v", ids)
	}

	// 2. 对外模型映射强制使用后台档位，即使客户端请求带 (low) 后缀也覆盖为 xhigh
	got, err := service.mappedModel("gemini-4-neon")
	if err != nil || got != "gemini-4-neon(xhigh)" {
		t.Fatalf("neon got=%q err=%v", got, err)
	}
	got, err = service.mappedModel("models/gemini-4-neon(low)")
	if err != nil || got != "gemini-4-neon(xhigh)" {
		t.Fatalf("neon(low) got=%q err=%v", got, err)
	}
	got, err = service.mappedModel("gemini-4-argon")
	if err != nil || got != "gemini-4-argon(low)" {
		t.Fatalf("argon got=%q err=%v", got, err)
	}

	// 3. 白名单之外的模型返回 ErrModelNotFound
	_, err = service.mappedModel("gemini-3.5-flash-lite")
	if !errors.Is(err, aistudio.ErrModelNotFound) {
		t.Fatalf("non-allowlisted err=%v", err)
	}

	// 4. 清空白名单恢复全部可见
	if err := service.SetModelCatalogFilter("", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := service.mappedModel("gemini-3.5-flash-lite"); err != nil || got != "gemini-3.5-flash-lite" {
		t.Fatalf("cleared got=%q err=%v", got, err)
	}
}
