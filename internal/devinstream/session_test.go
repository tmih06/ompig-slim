// Package devinstream guards how a Session shows, saves and recovers from the
// reasoning stream of the vendored Devin transport.
package devinstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	_ "github.com/MichaelKinsy/PiG/ai/all"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"

	"ompig-slim/internal/loopguard"
)

const (
	thinkingField = 9
	textField     = 3
	toolCallField = 6
	loopLine      = "Wait, the conflict check logic seems off; reconsidering it.\n"
)

// frame encodes one GetChatMessageResponse carrying a single length-delimited
// field in a Connect envelope.
func frame(field int, value []byte) []byte {
	message := binary.AppendUvarint(nil, uint64(field)<<3|2)
	message = binary.AppendUvarint(message, uint64(len(value)))
	message = append(message, value...)
	envelope := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(message)))
	return append(envelope, message...)
}

func textFrame(field int, value string) []byte {
	return frame(field, []byte(value))
}

func toolCallFrame(id, name, argsJSON string) []byte {
	var call []byte
	for _, f := range []struct {
		num int
		val string
	}{{1, id}, {2, name}, {3, argsJSON}} {
		call = binary.AppendUvarint(call, uint64(f.num)<<3|2)
		call = binary.AppendUvarint(call, uint64(len(f.val)))
		call = append(call, f.val...)
	}
	return frame(toolCallField, call)
}

func requestText(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) < 5 {
		t.Errorf("request body: %d bytes, %v", len(body), err)
		return ""
	}
	payload := body[5:]
	if r.Header.Get("Connect-Content-Encoding") == "gzip" {
		reader, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			t.Error(err)
			return ""
		}
		if payload, err = io.ReadAll(reader); err != nil {
			t.Error(err)
		}
	}
	return string(payload)
}

type savedMessage struct {
	Role         string `json:"role"`
	StopReason   string `json:"stopReason"`
	ErrorMessage string `json:"errorMessage"`
	Content      []struct {
		Type     string `json:"type"`
		Thinking string `json:"thinking"`
		Name     string `json:"name"`
	} `json:"content"`
	Diagnostics []struct {
		Details map[string]any `json:"details"`
	} `json:"diagnostics"`
}

func (m savedMessage) thinking() string {
	var all strings.Builder
	for _, block := range m.Content {
		all.WriteString(block.Thinking)
	}
	return all.String()
}

func newFixtureSession(t *testing.T, serverURL string) (*coding.Session, func()) {
	t.Helper()
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())

	cwd, dir := t.TempDir(), t.TempDir()
	config, err := json.Marshal(map[string]any{"providers": map[string]any{"devin-fixture": map[string]any{
		"api": "devin-agent", "baseUrl": serverURL, "apiKey": "fixture-key",
		"models": []any{map[string]any{"id": "fixture", "name": "fixture", "reasoning": true, "contextWindow": 1 << 20, "maxTokens": 1 << 17}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	settings := coding.NewInMemorySettingsManager(coding.Settings{})
	services, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: dir, SettingsManager: settings})
	if err != nil {
		t.Fatal(err)
	}
	model, err := coding.BuildModel("devin-fixture/fixture", services)
	if err != nil {
		services.Close()
		t.Fatal(err)
	}
	loader := coding.NewDefaultResourceLoader(coding.DefaultResourceLoaderOptions{
		CWD: cwd, AgentDir: dir, SettingsManager: settings,
		NoExtensions: true, NoContextFiles: true, NoSkills: true, NoThemes: true, NoPromptTemplates: true,
		ExtensionFactories: []extension.InlineExtension{extension.NamedInlineExtension{
			Name: "tool-call-loop-guard", Factory: loopguard.Extension, Hidden: true,
		}},
	})
	if err := loader.Reload(); err != nil {
		services.Close()
		t.Fatal(err)
	}
	session, err := coding.NewSession(services, coding.SessionOptions{Model: model, ResourceLoader: loader})
	if err != nil {
		loader.Close()
		services.Close()
		t.Fatal(err)
	}
	cleanup := func() {
		session.Close()
		loader.Close()
		services.Close()
	}
	return session, cleanup
}

func TestSessionContinuesInTurnAfterThinkingLoopWithRequiredToolCall(t *testing.T) {
	const preLoop = "Design summary: write the output file first.\n"
	looping := append([][]byte{textFrame(thinkingField, preLoop)}, make([][]byte, 200)...)
	for i := 1; i < len(looping); i++ {
		looping[i] = textFrame(thinkingField, loopLine)
	}
	toolReply := [][]byte{
		toolCallFrame("call_1", "write", `{"path":"out.txt","content":"hello"}`),
	}
	doneReply := [][]byte{textFrame(textField, "Wrote out.txt.")}

	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := requestText(t, r)
		mu.Lock()
		requests = append(requests, body)
		idx := len(requests)
		mu.Unlock()
		var frames [][]byte
		switch idx {
		case 1:
			frames = looping
		case 2:
			frames = toolReply
		default:
			frames = doneReply
		}
		w.Header().Set("Content-Type", "application/connect+proto")
		for _, f := range frames {
			if _, err := w.Write(f); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	session, cleanup := newFixtureSession(t, server.URL)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := session.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3 (looping attempt + in-turn continuation + post-tool turn)", len(requests))
	}
	// Request 2 is the in-turn continuation: carries pre-loop analysis, notice,
	// toolChoice="required", and none of the looped line.
	if !strings.Contains(requests[1], strings.TrimSpace(preLoop)) {
		t.Error("continuation did not preserve pre-loop analysis")
	}
	if !strings.Contains(requests[1], `<system-interrupt reason="thinking_loop_detected">`) {
		t.Error("continuation did not carry thinking_loop_detected notice")
	}
	if !strings.Contains(requests[1], "required") {
		t.Error("continuation did not request toolChoice=required")
	}
	if strings.Contains(requests[1], strings.TrimSpace(loopLine)) {
		t.Error("continuation leaked repeated loop text back to the model")
	}
}

func TestSessionStopsSteersAndRetriesWhenContinuationAlsoLoops(t *testing.T) {
	// Requests 1 and 2 (attempt 1 + its in-turn continuation) both loop, so the
	// turn fails retryably with thinking_loop; loopguard injects a steer and
	// request 3 (the session retry) succeeds with cumulative snapshots.
	looping := make([][]byte, 200)
	for i := range looping {
		looping[i] = textFrame(thinkingField, loopLine)
	}
	const healthy = "First I read the task.\nThen I answer it.\n"
	snapshots := [][]byte{
		textFrame(thinkingField, healthy[:10]),
		textFrame(thinkingField, healthy[:30]),
		textFrame(thinkingField, healthy),
		textFrame(textField, "Done."),
	}

	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := requestText(t, r)
		mu.Lock()
		requests = append(requests, body)
		frames := snapshots
		if len(requests) <= 2 {
			frames = looping
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/connect+proto")
		for _, f := range frames {
			if _, err := w.Write(f); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	session, cleanup := newFixtureSession(t, server.URL)
	defer cleanup()

	var shown []string
	unsubscribe := session.Subscribe(func(event agent.AgentEvent) {
		update, ok := event.(agent.MessageUpdateEvent)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch delta := update.AssistantMessageEvent.(type) {
		case ai.ThinkingStartEvent:
			shown = append(shown, "")
		case ai.ThinkingDeltaEvent:
			shown[len(shown)-1] += delta.Delta
		}
	})
	defer unsubscribe()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := session.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}

	file := session.Inner().GetSessionFile()
	if file == nil {
		t.Fatal("no durable session file")
	}
	log, err := os.ReadFile(*file)
	if err != nil {
		t.Fatal(err)
	}
	var saved []savedMessage
	for line := range strings.Lines(string(log)) {
		var entry struct {
			Message savedMessage `json:"message"`
		}
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Message.Role == "assistant" {
			saved = append(saved, entry.Message)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 || len(saved) != 2 || len(shown) != 2 {
		t.Fatalf("requests %d, saved responses %d, shown responses %d, want 3/2/2", len(requests), len(saved), len(shown))
	}
	if got := strings.Count(requests[2], `<system-interrupt reason="thinking_loop_detected">`); got != 1 {
		t.Errorf("session retry carries %d thinking-loop steers, want 1", got)
	}
	if got := strings.Count(string(log), `"customType":"thinking-loop-redirect"`); got != 1 {
		t.Errorf("session saved %d steers, want 1", got)
	}
	for i := range saved {
		if saved[i].thinking() != shown[i] {
			t.Errorf("response %d: saved %d bytes of reasoning, showed %d", i, len(saved[i].thinking()), len(shown[i]))
		}
	}
	stopped := saved[0]
	if stopped.StopReason != "error" || !strings.Contains(stopped.ErrorMessage, "thinking loop") {
		t.Errorf("looping response: %q %q", stopped.StopReason, stopped.ErrorMessage)
	}
	if len(stopped.Diagnostics) == 0 || stopped.Diagnostics[0].Details["code"] != "thinking_loop" {
		t.Errorf("diagnostics %v", stopped.Diagnostics)
	}
	if strings.Contains(requests[2], loopLine) {
		t.Error("the session retry sent the looping reasoning back to the model")
	}
	if saved[1].thinking() != healthy || saved[1].StopReason != "stop" {
		t.Errorf("retried response: %q %q", saved[1].StopReason, saved[1].thinking())
	}
}
