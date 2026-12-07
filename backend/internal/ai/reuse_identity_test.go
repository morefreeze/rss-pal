package ai

import (
	"context"
	"testing"

	"github.com/bytedance/rss-pal/internal/airouting"
)

func TestDefaultReusePinsModelAndChangesIdentity(t *testing.T) {
	s := NewSummarizerWithModel("test", "https://provider.example", "model-a")
	model := "model-a"
	calls := 0
	s.SetArticleResolver(func(context.Context, int) (airouting.Target, error) {
		calls++
		return airouting.Target{Model: model, BaseURL: "https://provider.example", APIKey: "test"}, nil
	})
	first, keyA, err := s.ForDefaultReuse(context.Background(), "body")
	if err != nil {
		t.Fatal(err)
	}
	model = "model-b"
	_, keyB, err := s.ForDefaultReuse(context.Background(), "body")
	if err != nil || keyA == keyB {
		t.Fatalf("model not bound: %s %s %v", keyA, keyB, err)
	}
	if first.forArticle(context.Background(), "body").model != "model-a" || calls != 2 {
		t.Fatal("cached generator routing was not pinned")
	}
	first.defaultSummaryReasoning = !first.defaultSummaryReasoning
	_, keyC, err := first.ForDefaultReuse(context.Background(), "body")
	if err != nil || keyC == keyA {
		t.Fatal("reasoning policy not bound")
	}
}
