package codingagent

// ompig-slim addition: quota of a provider that signs in by itself.

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
)

func TestSelfAuthenticatedQuotaReachesThePromptBar(t *testing.T) {
	limit := promptTestLimit("5h", .25, 0)
	service := NewUsageService(UsageServiceOptions{Providers: []*ai.UsageProvider{{
		ID:                "acp-test",
		SelfAuthenticated: true,
		FetchUsage: func(context.Context, ai.UsageFetchParams, ai.UsageFetchContext) (*ai.UsageReport, error) {
			return &ai.UsageReport{Provider: "acp-test", Limits: []ai.UsageLimit{limit}}, nil
		},
	}}})
	ctx, cancel := context.WithCancel(t.Context())
	m := &InteractiveMode{backgroundCtx: ctx, uiTaskCh: make(chan func(), 8), tuiInst: tui.NewWithOutput(io.Discard, 100, 30), editor: tui.NewEditor()}
	t.Cleanup(func() { cancel(); m.backgroundTasks.Wait() })
	m.opts.UsageService = service
	m.opts.Model = &ai.Model{ID: "model", ProviderMeta: ai.ProviderMetadata{ProviderID: "acp-test"}}
	m.refreshPromptQuota(ctx)
	select {
	case publish := <-m.uiTaskCh:
		publish()
	case <-time.After(2 * time.Second):
		t.Fatal("quota was not delivered")
	}
	if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "5h ") || !strings.Contains(label, "75% left") {
		t.Fatalf("prompt quota = %q, want the harness's 5 hour window", label)
	}
}
