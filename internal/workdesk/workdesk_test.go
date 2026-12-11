package workdesk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/MichaelKinsy/PiG/ai/all"
	"ompig-slim/internal/nightshiftworker"
	"ompig-slim/internal/privatefs"
	"ompig-slim/internal/workdesk"
)

// fixture isolates credentials and serves the real provider protocol without paid calls.
func fixture(t *testing.T, serve http.HandlerFunc) (string, string) {
	t.Helper()
	return fixtureModel(t, 128000, serve)
}

func fixtureModel(t *testing.T, contextWindow int, serve http.HandlerFunc) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("PIG_HOME", home)
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("OMPIG_SLIM_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("PI_OFFLINE", "1")
	if err := os.MkdirAll(filepath.Join(home, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(serve)
	t.Cleanup(server.Close)
	raw, _ := json.Marshal(map[string]any{"providers": map[string]any{"desk-fixture": map[string]any{
		"api": "openai-completions", "baseUrl": server.URL + "/v1", "apiKey": "fixture-key",
		"models": []any{map[string]any{"id": "fixture", "name": "fixture", "contextWindow": contextWindow, "maxTokens": 1024}},
	}}})
	if err := os.WriteFile(filepath.Join(home, "agent", "models.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return t.TempDir(), t.TempDir()
}

// answer emits an OpenAI SSE final answer for the production provider parser.
func answer(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	delta, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}}})
	fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", delta)
}

// TestRunResumeAndStatus observes one durable assignment through the public command seam.
func TestRunAcceptsControlFileWhileActive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PIG_HOME", home)
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("OMPIG_SLIM_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("PI_OFFLINE", "1")
	if err := os.MkdirAll(filepath.Join(home, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(firstStarted)
			<-release
		}
		answer(w, "handled")
	}))
	defer server.Close()
	var releaseOnce sync.Once
	releaseFirstResponse := func() {
		releaseOnce.Do(func() { close(release) })
	}
	defer releaseFirstResponse()
	raw, _ := json.Marshal(map[string]any{"providers": map[string]any{"desk-fixture": map[string]any{
		"api": "openai-completions", "baseUrl": server.URL + "/v1", "apiKey": "fixture-key",
		"models": []any{map[string]any{"id": "fixture", "name": "fixture", "contextWindow": 128000, "maxTokens": 1024}},
	}}})
	if err := os.WriteFile(filepath.Join(home, "agent", "models.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	state, cwd := t.TempDir(), t.TempDir()
	control := filepath.Join(state, "control.jsonl")
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "task-1", "--control-file", control, "do the work"}
	result := make(chan error, 1)
	go func() {
		var out bytes.Buffer
		result <- workdesk.Run(context.Background(), args, &out)
	}()
	<-firstStarted
	if err := os.WriteFile(control, []byte(`{"content":"also inspect the failing test"}
`), 0600); err != nil {
		t.Fatal(err)
	}
	// Synchronize on the admission itself, not on a guessed poll delay:
	// Inspect counts input submissions, so a second input submission means
	// the watcher consumed the control line while the first turn ran.
	admitted := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if inspection, err := workdesk.Inspect(context.Background(), state, "", workdesk.Extension{}); err == nil && inspection.Result.Turn >= 2 {
			admitted = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !admitted {
		t.Fatal("control input was not admitted while the run was active")
	}
	releaseFirstResponse()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("durable run did not finish")
	}
	if calls.Load() < 2 {
		t.Fatalf("provider calls = %d, control input was not executed", calls.Load())
	}
}

func TestProgressCheckpointUpdatesInspectsAndResumes(t *testing.T) {
	var calls atomic.Int32
	var resumedBody string
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioReadBody(r)
		switch calls.Add(1) {
		case 1:
			toolCall(w, "update_progress", map[string]any{
				"criteria": []string{"change is implemented"}, "completedWork": []string{"added the change"},
				"currentStep": "verify", "constraints": []string{"keep the assignment immutable"},
				"decisions": []string{"use the canonical durable store"}, "blockers": []string{}, "nextAction": "run checks",
			})
		default:
			resumedBody = body
			answer(w, "continued from checkpoint")
		}
	})
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "progress-1", "Implement and verify"}
	var out bytes.Buffer
	if err := runWorker(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resumedBody, "added the change") {
		t.Fatalf("resume context omitted committed progress: %s", resumedBody)
	}
	var result struct {
		Progress nightshiftworker.ProgressView `json:"progress"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Progress.Present || result.Progress.Checkpoint == nil || result.Progress.Checkpoint.Revision != 1 {
		t.Fatalf("run progress: %+v", result.Progress)
	}
	if err := os.Remove(filepath.Join(os.Getenv("OMPIG_SLIM_CODING_AGENT_DIR"), "models.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWorker(context.Background(), []string{"status", "--state", state}, &out); err != nil {
		t.Fatal(err)
	}
	var status struct {
		Progress nightshiftworker.ProgressView `json:"progress"`
	}
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.Progress.Present || status.Progress.Checkpoint.NextAction != "run checks" {
		t.Fatalf("status progress: %+v", status.Progress)
	}
}

func TestRunResumeAndStatus(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); answer(w, "Implemented and verified.") })
	eventsPath := filepath.Join(state, "events.jsonl")
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "ticket-1", "--events-file", eventsPath, "Fix the fixture"}
	for _, command := range [][]string{args, {"resume", "--state", state}, {"status", "--state", state}, args} {
		if command[0] == "status" {
			makeWidePath(t, state)
			assertWidePath(t, state)
		}
		var out bytes.Buffer
		if err := workdesk.Run(context.Background(), command, &out); err != nil {
			t.Fatal(err)
		}
		if command[0] == "status" {
			assertWidePath(t, state)
		}
		var result struct {
			Status string `json:"status"`
			Answer string `json:"answer"`
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("%s: %v", out.String(), err)
		}
		if result.Status != "done" || !strings.Contains(result.Answer, "Implemented") {
			t.Fatalf("result: %s", out.String())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("duplicate execution: %d requests", calls.Load())
	}
	for _, path := range []string{state, filepath.Join(state, "job.json"), filepath.Join(state, "session.sqlite")} {
		assertStatePrivatePath(t, path)
	}
	events, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(events), `"type":"text"`) {
		t.Fatalf("missing structured worker event: %s", events)
	}
}

func TestEventsFilePreservesExistingParentPermissions(t *testing.T) {
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) { answer(w, "ok") })
	existingDir := t.TempDir()
	makeWidePath(t, existingDir)
	assertWidePath(t, existingDir)

	eventsPath := filepath.Join(existingDir, "worker-events.jsonl")
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "events-parent-1", "--events-file", eventsPath, "Record events"}
	var out bytes.Buffer
	if err := workdesk.Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	assertWidePath(t, existingDir)
	assertStatePrivatePath(t, eventsPath)

	state2, cwd2 := fixture(t, func(w http.ResponseWriter, r *http.Request) { answer(w, "ok") })
	missingDir := filepath.Join(t.TempDir(), "nested-events")
	nestedEventsPath := filepath.Join(missingDir, "worker-events.jsonl")
	args2 := []string{"run", "--state", state2, "--cwd", cwd2, "--model", "desk-fixture/fixture", "--request-id", "events-parent-2", "--events-file", nestedEventsPath, "Record events"}
	out.Reset()
	if err := workdesk.Run(context.Background(), args2, &out); err != nil {
		t.Fatal(err)
	}
	assertStatePrivatePath(t, missingDir)
	assertStatePrivatePath(t, nestedEventsPath)
}

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	prev, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, prev)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func seedFreshMetadataSnapshot(t *testing.T, agentDir string) {
	t.Helper()
	now := time.Now().UnixMilli()
	raw, err := json.Marshal(map[string]any{
		"version":   1,
		"fetchedAt": now,
		"checkedAt": now,
		"rows":      []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "models-metadata.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunRefreshesAccountCatalogWhenModelNotCached(t *testing.T) {
	unsetEnvForTest(t, "PI_OFFLINE")
	unsetEnvForTest(t, "PIG_OFFLINE")
	home := t.TempDir()
	agentDir := filepath.Join(home, "agent")
	t.Setenv("PIG_HOME", home)
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("OMPIG_SLIM_CODING_AGENT_DIR", agentDir)
	t.Setenv("MISTRAL_API_KEY", "fixture-mistral-key")
	if err := privatefs.EnsurePrivateDir(agentDir); err != nil {
		t.Fatal(err)
	}
	seedFreshMetadataSnapshot(t, agentDir)
	var catalogCalls, chatCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/model-catalog":
			catalogCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"id":"discovered-account-model","label":"Discovered","max_context_length":128000,"capabilities":{"completion_chat":true,"function_calling":true}}]}`))
		case "/v1/chat/completions":
			chatCalls.Add(1)
			answer(w, "discovered answer")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	modelsRaw, err := json.Marshal(map[string]any{
		"providers": map[string]any{
			"mistral": map[string]any{"baseUrl": server.URL + "/v1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), modelsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	state, cwd := t.TempDir(), t.TempDir()
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "mistral/discovered-account-model", "--request-id", "discover-1", "Say hi"}
	var out bytes.Buffer
	if err := workdesk.Run(t.Context(), args, &out); err != nil {
		t.Fatalf("durable run with uncached account model failed: %v", err)
	}
	var result workdesk.Result
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("decode receipt: %v\n%s", err, out.String())
	}
	if result.Status != "done" || !strings.Contains(result.Answer, "discovered answer") {
		t.Fatalf("unexpected receipt: %+v", result)
	}
	if catalogCalls.Load() != 1 || chatCalls.Load() != 1 {
		t.Fatalf("catalog calls = %d, chat calls = %d, want 1 and 1", catalogCalls.Load(), chatCalls.Load())
	}

	// Second run in a fresh state dir should hit the cached models-store.json
	// without re-fetching the model catalog.
	out.Reset()
	state2 := t.TempDir()
	args2 := []string{"run", "--state", state2, "--cwd", cwd, "--model", "mistral/discovered-account-model", "--request-id", "discover-2", "Say hi again"}
	if err := workdesk.Run(t.Context(), args2, &out); err != nil {
		t.Fatalf("second durable run with cached model failed: %v", err)
	}
	if catalogCalls.Load() != 1 {
		t.Errorf("catalog calls after cache warm = %d, want 1", catalogCalls.Load())
	}
}

func TestRunModelRefreshRespectsDeadline(t *testing.T) {
	unsetEnvForTest(t, "PI_OFFLINE")
	unsetEnvForTest(t, "PIG_OFFLINE")
	home := t.TempDir()
	agentDir := filepath.Join(home, "agent")
	t.Setenv("PIG_HOME", home)
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("OMPIG_SLIM_CODING_AGENT_DIR", agentDir)
	t.Setenv("MISTRAL_API_KEY", "fixture-mistral-key")
	if err := privatefs.EnsurePrivateDir(agentDir); err != nil {
		t.Fatal(err)
	}
	seedFreshMetadataSnapshot(t, agentDir)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var catalogCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/model-catalog" {
			catalogCalls.Add(1)
			cancel()
			<-r.Context().Done()
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	modelsRaw, err := json.Marshal(map[string]any{
		"providers": map[string]any{
			"mistral": map[string]any{"baseUrl": server.URL + "/v1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), modelsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	state, cwd := t.TempDir(), t.TempDir()
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "mistral/never-cached-model", "--request-id", "discover-timeout", "Say hi"}
	var out bytes.Buffer
	start := time.Now()
	err = workdesk.Run(ctx, args, &out)
	if err == nil {
		t.Fatal("expected error when model catalog refresh times out")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("refresh timeout took %v, want prompt cancellation", elapsed)
	}
	if catalogCalls.Load() != 1 {
		t.Errorf("catalog calls = %d, want 1", catalogCalls.Load())
	}
}
