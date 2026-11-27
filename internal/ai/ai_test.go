package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workorder/internal/sitecfg"
)

func newEngine(t *testing.T, baseURL string) *Engine {
	t.Helper()
	return New(nil, baseURL, "test-model", "", 2*time.Second, sitecfg.Default())
}

func TestHandoffRule(t *testing.T) {
	engine := newEngine(t, "")
	result := engine.Reply(context.Background(), []Message{{Role: "visitor", Content: "我要投诉"}})
	if !result.Handoff || result.Source != "rule-handoff" {
		t.Fatalf("result = %+v", result)
	}
}

func TestPriceRuleDoesNotQuote(t *testing.T) {
	engine := newEngine(t, "")
	result := engine.Reply(context.Background(), []Message{{Role: "visitor", Content: "名片多少钱"}})
	if result.Handoff {
		t.Fatal("价格问题不应直接转人工")
	}
	if !strings.Contains(result.Text, "千字 5 元") {
		t.Errorf("text = %q", result.Text)
	}
}

func TestKBRetrieval(t *testing.T) {
	dir := t.TempDir()
	content := "# 常见问题\n\n## 多久出货\n常规 3 个工作日，加急请备注。\n\n## 怎么付款\n微信或支付宝。\n"
	if err := os.WriteFile(filepath.Join(dir, "faq.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(t, "")
	if err := engine.LoadKB(dir); err != nil {
		t.Fatal(err)
	}
	if len(engine.KB) < 2 {
		t.Fatalf("chunks = %d", len(engine.KB))
	}
	result := engine.Reply(context.Background(), []Message{{Role: "visitor", Content: "多久出货"}})
	if !strings.Contains(result.Text, "3 个工作日") {
		t.Errorf("text = %q source = %s", result.Text, result.Source)
	}
	if !strings.HasPrefix(result.Source, "kb:") {
		t.Errorf("source = %q", result.Source)
	}
}

func TestLLMSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %s", r.Header.Get("Content-Type"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"这是模型回复"}}]}`))
	}))
	defer server.Close()
	engine := newEngine(t, server.URL)
	result := engine.Reply(context.Background(), []Message{{Role: "visitor", Content: "介绍一下你们"}})
	if result.Text != "这是模型回复" || result.Source != "llm" {
		t.Fatalf("result = %+v", result)
	}
}

func TestLLMFailureFallsBackToRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	engine := newEngine(t, server.URL)
	result := engine.Reply(context.Background(), []Message{{Role: "visitor", Content: "你们在哪"}})
	if result.Source != "rule-default" {
		t.Errorf("source = %q", result.Source)
	}
	if result.Text == "" {
		t.Error("应有兜底回复")
	}
}

func TestReplyIsBounded(t *testing.T) {
	engine := newEngine(t, "")
	long := strings.Repeat("很长的回答", 200)
	result := engine.Reply(context.Background(), []Message{{Role: "visitor", Content: long}})
	if len([]rune(result.Text)) > 900 {
		t.Errorf("回复过长: %d", len([]rune(result.Text)))
	}
}
