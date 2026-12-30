package app

import (
	"context"
	"net/http"
	"testing"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
)

// TestBeginRetryPassSkips503 验证上游 503 不会触发全池退避重试轮
func TestBeginRetryPassSkips503(t *testing.T) {
	service := &trackedService{requests: newRequestRegistry(context.Background())}
	retry := &generateRetry{passesLeft: generateRetryPasses}
	err503 := &aistudio.RPCError{Method: "GenerateContent", StatusCode: http.StatusServiceUnavailable, Message: "Service Unavailable"}
	if service.beginRetryPass(context.Background(), "req-1", "gemini", retry, "account", err503) {
		t.Fatal("503 must not start full-pool retry pass")
	}
	if retry.passesLeft != generateRetryPasses {
		t.Fatalf("passesLeft changed to %d", retry.passesLeft)
	}
}
