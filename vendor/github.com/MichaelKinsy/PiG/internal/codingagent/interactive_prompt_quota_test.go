package codingagent

import (
	"context"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func promptTestLimit(id string, fraction float64, reset int64) ai.UsageLimit {
	durations := map[string]time.Duration{"5h": 5 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}
	window := &ai.UsageWindow{ID: id, ResetsAt: &reset}
	if duration, ok := durations[id]; ok {
		window.DurationMs = new(duration.Milliseconds())
	}
	return ai.UsageLimit{ID: id, Scope: ai.UsageScope{WindowID: id}, Window: window, Amount: ai.UsageAmount{UsedFraction: &fraction}}
}

func TestPromptQuotaTotalsAndEssentialWindow(t *testing.T) {
	later := time.Now().Add(4 * time.Hour).UnixMilli()
	sooner := time.Now().Add(2 * time.Hour).UnixMilli()
	snapshot := ai.UsageSnapshot{Reports: []ai.UsageReport{
		{Provider: "openai-codex", Limits: []ai.UsageLimit{promptTestLimit("5h", .8, sooner), promptTestLimit("7d", .2, later)}},
		{Provider: "openai-codex", Limits: []ai.UsageLimit{promptTestLimit("5h", .2, later), promptTestLimit("7d", .6, later)}},
		{Provider: "other", Limits: []ai.UsageLimit{promptTestLimit("monthly", 1, sooner)}},
	}}
	windows := promptQuotaWindows(snapshot, "openai-codex", "luna-6")
	if len(windows) != 2 || windows[0].used != .5 || windows[0].resetsAt != sooner {
		t.Fatalf("wrong account total or next reset: %+v", windows)
	}
	m := &InteractiveMode{opts: InteractiveModeOptions{Model: &ai.Model{ID: "luna-6", ProviderMeta: ai.ProviderMetadata{ProviderID: "openai-codex"}}}, promptQuota: &promptQuotaState{loaded: true, snapshot: snapshot}}
	m.opts.UsageAccountKey = func(string) (*string, bool) { return nil, true }
	label := m.promptQuotaLabel(200)
	if strings.Contains(label, "luna-6") || strings.Contains(strings.ToLower(label), "codex") {
		t.Fatalf("quota label included model/provider: %q", label)
	}
	wantBar := renderPromptQuotaBar(.5, ai.UsageStatusOK, 12)
	if !strings.Contains(label, wantBar) {
		t.Fatalf("quota does not use the compact prompt bar: %q", label)
	}
	if strings.Count(label, "■") != 6 || strings.Count(label, "□") != 6 ||
		!strings.Contains(label, "5h") || !strings.Contains(label, "50% left") ||
		!strings.Contains(label, "reset 2h") || strings.Contains(label, "7d") {
		t.Fatalf("wrong essential quota: %q", label)
	}

	minimumWidth := widthx.VisibleWidth(label)
	if compact := m.promptQuotaLabel(minimumWidth); widthx.VisibleWidth(compact) != minimumWidth {
		t.Fatalf("bar did not shrink to 12 cells: %q", compact)
	}
	if compact := m.promptQuotaLabel(minimumWidth - 1); compact != "" {
		t.Fatalf("bar rendered without enough room for its fields: %q", compact)
	}

	// A more depleted weekly quota does not override the shorter window.
	m.promptQuota.snapshot.Reports[0].Limits[1].Amount.UsedFraction = new(1.0)
	m.promptQuota.snapshot.Reports[1].Limits[1].Amount.UsedFraction = new(.8)
	label = m.promptQuotaLabel(200)
	if !strings.Contains(label, "5h") || !strings.Contains(label, "50% left") || strings.Contains(label, "7d") {
		t.Fatalf("did not retain the shortest window: %q", label)
	}
	m.promptQuota.snapshot.UnavailableAccounts = []ai.UsageUnavailableAccount{{Provider: "openai-codex"}}
	if label = m.promptQuotaLabel(200); !strings.Contains(label, "partial") {
		t.Fatalf("incomplete totals were presented as complete: %q", label)
	}
	m.editor = tui.NewEditor()
	m.editor.TopRightStatus = m.promptQuotaLabel
	if row := m.editor.Render(200)[0]; !strings.Contains(row, "50% left") {
		t.Fatalf("quota did not reach the prompt border: %q", row)
	}

	// An earlier weekly reset still does not override the five-hour window.
	nearest := time.Now().Add(time.Hour).UnixMilli()
	m.promptQuota.snapshot.Reports[0].Limits[1].Window.ResetsAt = &nearest
	if label = m.promptQuotaLabel(200); !strings.Contains(label, "5h") {
		t.Fatalf("reset time overrode window duration: %q", label)
	}

	// Select the shortest duration even when it is not the first window.
	for i := range m.promptQuota.snapshot.Reports[:2] {
		limits := m.promptQuota.snapshot.Reports[i].Limits
		limits[0], limits[1] = limits[1], limits[0]
	}
	if label = m.promptQuotaLabel(200); !strings.Contains(label, "5h") {
		t.Fatalf("window order overrode duration: %q", label)
	}

	// Select a different model and provider without waiting for another network fetch.
	m.opts.Model = &ai.Model{ID: "different", ProviderMeta: ai.ProviderMetadata{ProviderID: "other"}}
	if label = m.promptQuotaLabel(200); strings.Contains(label, "different") || !strings.Contains(label, "monthly") || !strings.Contains(label, "0% left") {
		t.Fatalf("model switch retained the old quota: %q", label)
	}
	m.opts.Model.ProviderMeta.ProviderID = "unsupported"
	if label = m.promptQuotaLabel(200); label != "" {
		t.Fatalf("missing quota should be hidden: %q", label)
	}
	if row := m.editor.Render(200)[0]; strings.Contains(row, "%") || strings.Contains(row, "quota") {
		t.Fatalf("unavailable quota was not cleared from the border: %q", row)
	}
	m.opts.Model.ProviderMeta.ProviderID = "openai-codex"
	m.promptQuota.loaded = false
	if label = m.promptQuotaLabel(200); label != "" {
		t.Fatalf("loading quota should be hidden: %q", label)
	}
	m.promptQuota.loaded, m.promptQuota.failed = true, true
	if label = m.promptQuotaLabel(200); label != "" {
		t.Fatalf("failed quota fetch should be hidden: %q", label)
	}
}

func TestPromptQuotaWeightsCapacityAndFiltersModels(t *testing.T) {
	a, b := promptTestLimit("monthly", 1, 0), promptTestLimit("monthly", 0, 0)
	a.Amount.Limit = new(100.0)
	b.Amount.Limit = new(900.0)
	modelOnly := promptTestLimit("special", 1, 0)
	modelOnly.Scope.ModelID = "another-model"
	invalid := promptTestLimit("invalid", math.NaN(), 0)
	snapshot := ai.UsageSnapshot{Reports: []ai.UsageReport{{Provider: "test", Limits: []ai.UsageLimit{a, modelOnly, invalid}}, {Provider: "test", Limits: []ai.UsageLimit{b}}}}
	windows := promptQuotaWindows(snapshot, "test", "selected-model")
	if len(windows) != 1 || math.Abs(windows[0].used-.1) > 1e-9 {
		t.Fatalf("wrong weighted total or model filtering: %+v", windows)
	}
}

func TestPromptQuotaUsesOnlyTheACPHarnessModelGroup(t *testing.T) {
	gemini := promptTestLimit("agy:gemini:5h", .2, 0)
	gemini.Scope.Provider, gemini.Scope.Tier = "acp-agy", "Gemini"
	claude := promptTestLimit("agy:claude:5h", .8, 0)
	claude.Scope.Provider, claude.Scope.Tier = "acp-agy", "Claude"
	snapshot := ai.UsageSnapshot{Reports: []ai.UsageReport{{Provider: "acp-agy", Limits: []ai.UsageLimit{gemini, claude}}}}
	windows := promptQuotaWindows(snapshot, "acp-agy", "claude-sonnet-4-5")
	if len(windows) != 1 || windows[0].used != .8 {
		t.Fatalf("Claude model did not select only the Claude quota group: %+v", windows)
	}
	windows = promptQuotaWindows(snapshot, "acp-agy", "gemini-3-pro")
	if len(windows) != 1 || windows[0].used != .2 {
		t.Fatalf("Gemini model did not select only the Gemini quota group: %+v", windows)
	}
}

func TestPromptQuotaShowsUnkeyedAmbientReportWithoutAccount(t *testing.T) {
	m := &InteractiveMode{
		opts: InteractiveModeOptions{Model: &ai.Model{ID: "selected", ProviderMeta: ai.ProviderMetadata{ProviderID: "acp-test"}}},
		promptQuota: &promptQuotaState{
			loaded: true,
			snapshot: ai.UsageSnapshot{Reports: []ai.UsageReport{
				{Provider: "acp-test", Limits: []ai.UsageLimit{promptTestLimit("5h", .4, 0)}},
			}},
		},
	}
	if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "5h ") || !strings.Contains(label, "60% left") {
		t.Fatalf("ambient unkeyed quota hidden: %q", label)
	}
}

func TestPromptQuotaDoesNotGuessTierForUnresolvedSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		selection *promptQuotaSelection
		visible   bool
	}{
		{name: "no resolver", visible: true},
		{name: "pending or failed", selection: &promptQuotaSelection{provider: "test", model: "selected"}},
		{name: "previous model", selection: &promptQuotaSelection{provider: "test", model: "previous", resolved: true, present: true, key: new("plus")}},
		{name: "previous provider", selection: &promptQuotaSelection{provider: "other", model: "selected", resolved: true, present: true, key: new("plus")}},
		{name: "no router account", selection: &promptQuotaSelection{provider: "test", model: "selected", resolved: true}, visible: true},
		{name: "missing report", selection: &promptQuotaSelection{provider: "test", model: "selected", resolved: true, present: true, key: new("missing")}},
		{name: "identity-less account", selection: &promptQuotaSelection{provider: "test", model: "selected", resolved: true, present: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &InteractiveMode{
				opts: InteractiveModeOptions{Model: &ai.Model{ID: "selected", ProviderMeta: ai.ProviderMetadata{ProviderID: "test"}}},
				promptQuota: &promptQuotaState{
					loaded:         true,
					selection:      tc.selection,
					activeAccounts: map[string]ai.UsageActiveAccount{"test": {AccountKey: new("plus")}},
					snapshot: ai.UsageSnapshot{Reports: []ai.UsageReport{
						{Provider: "test", Metadata: map[string]any{"planType": "plus", "accountKey": "plus"}, Limits: []ai.UsageLimit{promptTestLimit("7d", .9, 0)}},
					}},
				},
			}
			if label := m.promptQuotaLabel(100); (label != "") != tc.visible {
				t.Fatalf("quota label = %q, want visible = %v", label, tc.visible)
			}
		})
	}
}

type promptQuotaTestResolver struct {
	InteractiveSessionHandle
	resolve func(context.Context, *ai.Model) (*string, bool, error)
}

func (r promptQuotaTestResolver) ResolveUsageAccount(ctx context.Context, model *ai.Model) (*string, bool, error) {
	return r.resolve(ctx, model)
}

func TestPromptQuotaRefreshResolvesTierAndRejectsLateResults(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	m := &InteractiveMode{
		backgroundCtx: ctx,
		uiTaskCh:      make(chan func(), 8),
		tuiInst:       tui.NewWithOutput(io.Discard, 100, 30),
		editor:        tui.NewEditor(),
		promptQuota: &promptQuotaState{
			loaded:         true,
			activeAccounts: map[string]ai.UsageActiveAccount{"test": {AccountKey: new("plus")}},
			snapshot: ai.UsageSnapshot{Reports: []ai.UsageReport{
				{Provider: "test", Metadata: map[string]any{"planType": "plus", "accountKey": "plus"}, Limits: []ai.UsageLimit{promptTestLimit("7d", .9, 0)}},
				{Provider: "test", Metadata: map[string]any{"planType": "free", "accountKey": "free"}, Limits: []ai.UsageLimit{promptTestLimit("30d", .2, 0)}},
			}},
		},
	}
	t.Cleanup(func() { cancel(); m.backgroundTasks.Wait() })
	m.editor.TopRightStatus = m.promptQuotaLabel
	type request struct {
		model string
		reply chan string
	}
	requests := make(chan request, 8)
	m.opts.SessionHandle = promptQuotaTestResolver{resolve: func(ctx context.Context, model *ai.Model) (*string, bool, error) {
		r := request{model: model.ID, reply: make(chan string, 1)}
		requests <- r
		select {
		case key := <-r.reply:
			return &key, true, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}}
	switchTo := func(id string) request {
		t.Helper()
		m.opts.Model = &ai.Model{ID: id, ProviderMeta: ai.ProviderMetadata{ProviderID: "test"}}
		m.promptQuotaModelChanged()
		if selection := m.promptQuota.selection; selection != nil && selection.model == id {
			t.Fatalf("model switch started a route preview for %q", id)
		}
		m.refreshPromptQuotaAccount(ctx)
		if label := m.promptQuotaLabel(100); label != "" {
			t.Fatalf("pending route displayed default account quota: %q", label)
		}
		select {
		case r := <-requests:
			if r.model != id {
				t.Fatalf("resolved model %q, want %q", r.model, id)
			}
			return r
		case <-time.After(2 * time.Second):
			t.Fatal("quota refresh did not resolve the model's account")
			return request{}
		}
	}
	apply := func() {
		t.Helper()
		select {
		case publish := <-m.uiTaskCh:
			publish()
		case <-time.After(2 * time.Second):
			t.Fatal("account resolution was not delivered")
		}
	}
	old := switchTo("paid-model")
	current := switchTo("free-model")
	current.reply <- "free"
	apply()
	if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "30d ") || !strings.Contains(label, "80% left") {
		t.Fatalf("selected model did not use resolved free tier: %q", label)
	}
	old.reply <- "plus"
	apply()
	if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "30d ") {
		t.Fatalf("late resolution overwrote current model: %q", label)
	}
	// A confirmed route always supersedes a preview, including account rotation.
	m.opts.UsageAccountKey = func(string) (*string, bool) { return new("plus"), true }
	if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "7d ") {
		t.Fatalf("confirmed route did not override the preview: %q", label)
	}
	m.opts.UsageAccountKey = nil
	pending := switchTo("replacement-model")
	replacement := &promptQuotaState{}
	m.promptQuota = replacement
	pending.reply <- "plus"
	apply()
	if replacement.selection != nil {
		t.Fatal("old session published its selection to the replacement")
	}
}

type promptQuotaTestService struct {
	fetch  func(context.Context) (ai.UsageSnapshot, error)
	active func(context.Context, string) (ai.UsageActiveAccount, bool)
}

func (s promptQuotaTestService) FetchSnapshot(ctx context.Context, force bool) (ai.UsageSnapshot, error) {
	return s.fetch(ctx)
}
func (s promptQuotaTestService) ActiveAccount(ctx context.Context, provider string, _ ...*string) (ai.UsageActiveAccount, bool) {
	if s.active != nil {
		return s.active(ctx, provider)
	}
	return ai.UsageActiveAccount{}, false
}

func TestPromptQuotaRefreshPublishesOnOwnerAndRejectsReplacedSession(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := &InteractiveMode{uiTaskCh: make(chan func(), 8), tuiInst: tui.NewWithOutput(io.Discard, 100, 30), editor: tui.NewEditor()}
	m.opts.UsageService = promptQuotaTestService{fetch: func(context.Context) (ai.UsageSnapshot, error) {
		return ai.UsageSnapshot{Reports: []ai.UsageReport{{Provider: "test"}}}, nil
	}, active: func(context.Context, string) (ai.UsageActiveAccount, bool) {
		return ai.UsageActiveAccount{AccountKey: new("default")}, true
	}}
	m.refreshPromptQuota(ctx)
	var apply func()
	select {
	case apply = <-m.uiTaskCh:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh was not delivered")
	}
	if m.promptQuota.loaded {
		t.Fatal("worker mutated owner state")
	}
	apply()
	if !m.promptQuota.loaded || len(m.promptQuota.snapshot.Reports) != 1 {
		t.Fatal("owner did not publish quota")
	}
	if account := m.promptQuota.activeAccounts["test"]; account.AccountKey == nil || *account.AccountKey != "default" {
		t.Fatal("owner did not publish the default account")
	}
	m.refreshPromptQuota(ctx)
	select {
	case apply = <-m.uiTaskCh:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh was not delivered")
	}
	replacement := &promptQuotaState{}
	m.promptQuota = replacement
	apply()
	if replacement.loaded {
		t.Fatal("old session overwrote replacement quota")
	}
	cancel()
	m.backgroundTasks.Wait()
}

func TestPromptQuotaCancellationJoinsFetch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	m := &InteractiveMode{uiTaskCh: make(chan func(), 8)}
	m.opts.UsageService = promptQuotaTestService{fetch: func(ctx context.Context) (ai.UsageSnapshot, error) {
		close(started)
		<-ctx.Done()
		return ai.UsageSnapshot{}, errors.New("cancelled")
	}}
	m.startPromptQuota(ctx)
	<-started
	cancel()
	done := make(chan struct{})
	go func() { m.backgroundTasks.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("quota tasks outlived shutdown")
	}
}

func TestPromptQuotaKeepsFreeMonthlyAndPlusWeeklyTotalsSeparate(t *testing.T) {
	monthlyReset := time.Now().Add(20 * 24 * time.Hour).UnixMilli()
	weeklyReset := time.Now().Add(4 * 24 * time.Hour).UnixMilli()
	freeA, freeB := promptTestLimit("30d", .8, monthlyReset), promptTestLimit("30d", .6, monthlyReset)
	plus := promptTestLimit("7d", .2, weeklyReset)
	// Codex can use the same meter ID for different account window durations.
	freeA.ID, freeB.ID, plus.ID = "openai-codex:primary", "openai-codex:primary", "openai-codex:primary"
	snapshot := ai.UsageSnapshot{Reports: []ai.UsageReport{
		{Provider: "openai-codex", Metadata: map[string]any{"planType": "free", "accountKey": "free"}, Limits: []ai.UsageLimit{freeA}},
		{Provider: "openai-codex", Metadata: map[string]any{"planType": "free", "accountKey": "free"}, Limits: []ai.UsageLimit{freeB}},
		{Provider: "openai-codex", Metadata: map[string]any{"planType": "plus", "accountKey": "plus"}, Limits: []ai.UsageLimit{plus}},
	}}
	windows := promptQuotaWindows(snapshot, "openai-codex", "gpt-6-luna")
	if len(windows) != 2 || windows[0].label != "30d" || math.Abs(windows[0].used-.7) > 1e-9 || windows[0].resetsAt != monthlyReset || windows[1].label != "7d" || windows[1].used != .2 {
		t.Fatalf("free monthly quota was mixed with Plus weekly quota: %+v", windows)
	}
	m := &InteractiveMode{opts: InteractiveModeOptions{Model: &ai.Model{ID: "gpt-6-luna", ProviderMeta: ai.ProviderMetadata{ProviderID: "openai-codex"}}}, promptQuota: &promptQuotaState{loaded: true, snapshot: snapshot}}
	m.opts.UsageAccountKey = func(string) (*string, bool) { return new("free"), true }
	label := m.promptQuotaLabel(100)
	if !strings.HasPrefix(label, "30d ") || !strings.Contains(label, "30% left") || !strings.Contains(label, "reset 20d") || strings.Contains(label, "7d") {
		t.Fatalf("wrong monthly window or reset in prompt: %q", label)
	}
}

func TestPromptQuotaFollowsRoutedTierAndTotalsAllItsAccounts(t *testing.T) {
	for _, provider := range []string{"openai-codex", "future-quota-provider"} {
		t.Run(provider, func(t *testing.T) {
			monthlyReset := time.Now().Add(20 * 24 * time.Hour).UnixMilli()
			weeklyReset := time.Now().Add(4 * 24 * time.Hour).UnixMilli()
			snapshot := ai.UsageSnapshot{Reports: []ai.UsageReport{
				{Provider: provider, Metadata: map[string]any{"planType": "plus", "accountKey": "plus"}, Limits: []ai.UsageLimit{promptTestLimit("7d", .95, weeklyReset)}},
				{Provider: provider, Metadata: map[string]any{"planType": "free", "accountKey": "free-a"}, Limits: []ai.UsageLimit{promptTestLimit("30d", .2, monthlyReset)}},
				{Provider: provider, Metadata: map[string]any{"planType": "ChatGPT-Free", "accountKey": "free-b"}, Limits: []ai.UsageLimit{promptTestLimit("30d", .4, monthlyReset)}},
			}}
			m := &InteractiveMode{opts: InteractiveModeOptions{Model: &ai.Model{ID: "unlisted-future-model-a", ProviderMeta: ai.ProviderMetadata{ProviderID: provider}}}, promptQuota: &promptQuotaState{loaded: true, snapshot: snapshot}, editor: tui.NewEditor()}
			routes := map[string]string{}
			m.opts.UsageAccountKey = func(string) (*string, bool) {
				key, present := routes[m.opts.Model.ID]
				if !present {
					return nil, false
				}
				return &key, true
			}
			m.editor.TopRightStatus = m.promptQuotaLabel
			if label := m.promptQuotaLabel(100); label != "" {
				t.Fatalf("unknown route guessed a subscription tier: %q", label)
			}
			m.promptQuota.activeAccounts = map[string]ai.UsageActiveAccount{provider: {AccountKey: new("plus")}}
			if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "7d ") {
				t.Fatalf("no route did not fall back to the store's active account: %q", label)
			}
			routes[m.opts.Model.ID] = "free-a"
			assertFree := func() {
				t.Helper()
				label := m.promptQuotaLabel(100)
				if !strings.HasPrefix(label, "30d ") || !strings.Contains(label, "70% left") || strings.Contains(label, "7d") {
					t.Fatalf("Plus quota overrode the combined free tier: %q", label)
				}
			}
			assertFree()
			m.editor.Render(100)
			m.editor.NeedsRedraw()
			routes[m.opts.Model.ID] = "plus"
			if !m.editor.IsDirty() {
				t.Fatal("routed account change did not invalidate the border")
			}
			if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "7d ") || !strings.Contains(label, "5% left") {
				t.Fatalf("paid fallback retained the free bar: %q", label)
			}
			routes[m.opts.Model.ID] = "free-b"
			assertFree()
			m.editor.Render(100)
			m.editor.NeedsRedraw()
			m.opts.Model.ID = "unlisted-future-model-b"
			if !m.editor.IsDirty() {
				t.Fatal("switching models retained a stale account identity")
			}
			if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "7d ") {
				t.Fatalf("new model did not fall back to the store's active account: %q", label)
			}
			routes[m.opts.Model.ID] = "plus"
			if label := m.promptQuotaLabel(100); !strings.HasPrefix(label, "7d ") {
				t.Fatalf("new model ignored its actual paid route: %q", label)
			}
			m.opts.Model.ID = "unlisted-future-model-a"
			assertFree()
			routes[m.opts.Model.ID] = "missing-account"
			if label := m.promptQuotaLabel(100); label != "" {
				t.Fatalf("missing account quota fell back to another tier: %q", label)
			}
		})
	}
}

// TestPromptQuotaReadsMistralVibeCredits drives the shared prompt-quota path
// with the report the Mistral usage provider produces, so a Mistral session
// shows its Vibe Code allowance beside the context meter.
func TestPromptQuotaReadsMistralVibeCredits(t *testing.T) {
	used := 42.5
	fraction := used / 100
	reset := time.Now().Add(48 * time.Hour).UnixMilli()
	limit := ai.UsageLimit{
		ID:     "mistral:vibe-credits",
		Label:  "Vibe Credits",
		Scope:  ai.UsageScope{Provider: "mistral", WindowID: "monthly", Shared: true},
		Window: &ai.UsageWindow{ID: "monthly", Label: "Monthly", ResetsAt: &reset},
		Amount: ai.UsageAmount{Used: &used, UsedFraction: &fraction, Unit: ai.UsageUnitPercent},
		Status: ai.UsageStatusOK,
	}
	snapshot := ai.UsageSnapshot{Reports: []ai.UsageReport{{Provider: "mistral", Limits: []ai.UsageLimit{limit}}}}
	m := &InteractiveMode{
		opts:        InteractiveModeOptions{Model: &ai.Model{ID: "devstral-medium-latest", ProviderMeta: ai.ProviderMetadata{ProviderID: "mistral"}}},
		promptQuota: &promptQuotaState{loaded: true, snapshot: snapshot},
	}
	m.opts.UsageAccountKey = func(string) (*string, bool) { return nil, true }
	label := m.promptQuotaLabel(200)
	if !strings.Contains(label, "monthly") || !strings.Contains(label, "57% left") {
		t.Fatalf("Mistral allowance missing from the prompt quota: %q", label)
	}
	if strings.Contains(strings.ToLower(label), "mistral") {
		t.Fatalf("the prompt quota named the provider: %q", label)
	}
}

type previewUsageService struct{ t *testing.T }

func (s previewUsageService) FetchSnapshot(context.Context, bool) (ai.UsageSnapshot, error) {
	return ai.UsageSnapshot{}, nil
}

func (s previewUsageService) ActiveAccount(_ context.Context, _ string, key ...*string) (ai.UsageActiveAccount, bool) {
	if len(key) != 1 || key[0] == nil || *key[0] != "free" {
		s.t.Fatalf("usage board did not pass the previewed account: %v", key)
	}
	return ai.UsageActiveAccount{}, false
}

func TestUsageDashboardPreviewsThePendingRoute(t *testing.T) {
	model := &ai.Model{ID: "gpt-6-luna", ProviderMeta: ai.ProviderMetadata{ProviderID: "openai-codex"}}
	m := &InteractiveMode{
		opts: InteractiveModeOptions{Model: model, SessionHandle: promptQuotaTestResolver{resolve: func(context.Context, *ai.Model) (*string, bool, error) {
			return new("free"), true, nil
		}}},
	}
	service := previewUsageService{t: t}
	account, ok := m.resolveUsageActiveAccount(context.Background(), service, "openai-codex")
	if !ok || account.AccountKey == nil || *account.AccountKey != "free" {
		t.Fatalf("resolved account = %+v, ok=%v", account, ok)
	}
}

type fallbackUsageService struct{}

func (fallbackUsageService) FetchSnapshot(context.Context, bool) (ai.UsageSnapshot, error) {
	return ai.UsageSnapshot{}, nil
}

func (fallbackUsageService) ActiveAccount(context.Context, string, ...*string) (ai.UsageActiveAccount, bool) {
	return ai.UsageActiveAccount{AccountID: "selected-account"}, true
}

func TestUsageDashboardDoesNotShowSelectedAccountWhenPreviewFails(t *testing.T) {
	model := &ai.Model{ID: "gpt-6-luna", ProviderMeta: ai.ProviderMetadata{ProviderID: "openai-codex"}}
	m := &InteractiveMode{
		opts: InteractiveModeOptions{Model: model, SessionHandle: promptQuotaTestResolver{resolve: func(context.Context, *ai.Model) (*string, bool, error) {
			return nil, false, errors.New("remote broker unavailable")
		}}},
	}
	account, ok := m.resolveUsageActiveAccount(context.Background(), fallbackUsageService{}, "openai-codex")
	if ok {
		t.Fatalf("failed preview displayed a session account: %+v", account)
	}
}
