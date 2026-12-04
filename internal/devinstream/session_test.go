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
	loopLine      = "Wait, the conflict check logic seems off; reconsidering it.\n"
)

// frame encodes one GetChatMessageResponse carrying a single string field in a
// Connect envelope.
func frame(field int, value string) []byte {
	message := binary.AppendUvarint(nil, uint64(field)<<3|2)
	message = binary.AppendUvarint(message, uint64(len(value)))
	message = append(message, value...)
	envelope := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(message)))
	return append(envelope, message...)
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
		Thinking string `json:"thinking"`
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

func TestSessionStopsSteersAndRetriesAThinkingLoop(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())

	// The first two responses loop; the third streams cumulative snapshots.
	looping := make([][]byte, 3*(128<<10)/len(loopLine))
	for i := range looping {
		looping[i] = frame(thinkingField, loopLine)
	}
	const healthy = "First I read the task.\nThen I answer it.\n"
	snapshots := [][]byte{
		frame(thinkingField, healthy[:10]),
		frame(thinkingField, healthy[:30]),
		frame(thinkingField, healthy),
		frame(textField, "Done."),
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
		for _, frame := range frames {
			if _, err := w.Write(frame); err != nil {
				return // the client hangs up on a loop
			}
		}
	}))
	defer server.Close()

	cwd, dir := t.TempDir(), t.TempDir()
	config, err := json.Marshal(map[string]any{"providers": map[string]any{"devin-fixture": map[string]any{
		"api": "devin-agent", "baseUrl": server.URL, "apiKey": "fixture-key",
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
	defer services.Close()
	model, err := coding.BuildModel("devin-fixture/fixture", services)
	if err != nil {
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
		t.Fatal(err)
	}
	defer loader.Close()
	session, err := coding.NewSession(services, coding.SessionOptions{Model: model, ResourceLoader: loader})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// shown is the reasoning each response streamed to the interface.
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
	if len(requests) != 3 || len(saved) != 3 || len(shown) != 3 {
		t.Fatalf("requests %d, saved responses %d, shown responses %d, want 3 each", len(requests), len(saved), len(shown))
	}
	// Each stopped response earns one steer that the retry carries to the model.
	for i, want := range []int{0, 1, 2} {
		if got := strings.Count(requests[i], `<system-interrupt reason="thinking_loop_detected">`); got != want {
			t.Errorf("request %d carries %d thinking-loop steers, want %d", i+1, got, want)
		}
	}
	if got := strings.Count(string(log), `"customType":"thinking-loop-redirect"`); got != 2 {
		t.Errorf("session saved %d steers, want 2", got)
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
	if len(stopped.thinking()) > 129<<10 || !strings.HasPrefix(stopped.thinking(), loopLine+loopLine) {
		t.Errorf("looping response kept %d bytes", len(stopped.thinking()))
	}
	if len(stopped.Diagnostics) == 0 || stopped.Diagnostics[0].Details["code"] != "thinking_loop" {
		t.Errorf("diagnostics %v", stopped.Diagnostics)
	}
	if strings.Contains(requests[1], loopLine) || strings.Contains(requests[2], loopLine) {
		t.Error("the retry sent the looping reasoning back to the model")
	}
	if saved[2].thinking() != healthy || saved[2].StopReason != "stop" {
		t.Errorf("retried response: %q %q", saved[2].StopReason, saved[2].thinking())
	}
}
