package acp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestRosterReadsModelsAndThinkingLevels(t *testing.T) {
	var options []configOption
	if err := json.Unmarshal([]byte(`[
		{"id":"model","category":"model","currentValue":"a","options":[
			{"value":"a","name":"Model A"},
			{"group":"more","name":"More","options":[{"value":"b","name":"Model B","_meta":{"cognition.ai/supportsImages":false}}]}]},
		{"id":"effort","category":"thought_level","currentValue":"default","options":[
			{"value":"default","name":"Default"},{"value":"low"},{"value":"high"},{"value":"xhigh"}]}]`), &options); err != nil {
		t.Fatal(err)
	}
	caps := agentCapabilities{}
	caps.PromptCapabilities.Image = true
	models := readRoster(options, nil, 2000, caps).models("acp-x")
	if len(models) != 2 || models[0].ID != "a" || models[0].DisplayName != "Model A" || models[1].ID != "b" {
		t.Fatalf("models = %+v, want a and the grouped b", models)
	}
	if !slices.Contains(models[0].Input, ai.ModelInputImage) || slices.Contains(models[1].Input, ai.ModelInputImage) || models[0].Capabilities.ContextWindow != 2000 {
		t.Fatalf("inputs %v / %v and window %d disagree with the harness", models[0].Input, models[1].Input, models[0].Capabilities.ContextWindow)
	}
	levels := ai.GetSupportedThinkingLevels(models[0])
	if !slices.Equal(levels, []ai.ModelThinkingLevel{ai.ThinkingLow, ai.ThinkingHigh, ai.ThinkingXHigh}) {
		t.Fatalf("thinking levels = %v, want the harness's low/high/xhigh ladder", levels)
	}
	if models[0].ProviderMeta.API != ai.APIACP || models[0].ProviderMeta.ProviderID != "acp-x" {
		t.Fatalf("provider metadata = %+v", models[0].ProviderMeta)
	}
}

func TestRosterFallsBackToSessionModels(t *testing.T) {
	state := &modelState{}
	if err := json.Unmarshal([]byte(`{"currentModelId":"x","availableModels":[{"modelId":"x","name":"X"},{"modelId":"y"}]}`), state); err != nil {
		t.Fatal(err)
	}
	found := readRoster(nil, state, 0, agentCapabilities{})
	models := found.models("acp-y")
	if len(models) != 2 || models[1].DisplayName != "y" || models[0].Capabilities.ContextWindow != defaultContextWindow || models[0].ProviderMeta.Reasoning {
		t.Fatalf("models = %+v", models)
	}
	learned, changed := found.withContextWindow("y", 512)
	if !changed || learned.models("acp-y")[1].Capabilities.ContextWindow != 512 || found.Models[1].ContextWindow != 0 {
		t.Fatal("a learned context window must update a copy of the roster")
	}
}

func TestRosterRediscoveryPreservesLearnedContextWindows(t *testing.T) {
	b := newBridge(harness{id: "fake", name: "Fake"}, launch{}, &rosterCache{})
	b.setRoster(roster{Models: []rosterModel{{ID: "m1"}, {ID: "m2"}}})
	b.learnContextWindow("m2", 128000)
	rediscovered := b.setRoster(roster{Models: []rosterModel{{ID: "m2"}, {ID: "m3"}}})
	if len(rediscovered.Models) != 2 || rediscovered.Models[0].ContextWindow != 128000 {
		t.Fatalf("rediscovered roster = %+v, want the learned measurement in the form persisted to the cache", rediscovered.Models)
	}
	models := b.models()
	if len(models) != 2 || models[0].ID != "m2" || models[0].Capabilities.ContextWindow != 128000 {
		t.Fatalf("models = %+v, want m2 to keep its learned context window", models)
	}
	if models[1].Capabilities.ContextWindow == 128000 {
		t.Fatalf("m3 inherited an unrelated measurement: %+v", models[1])
	}
}

func TestRosterCachePersistsPrivately(t *testing.T) {
	cache := &rosterCache{path: filepath.Join(t.TempDir(), "agent", rosterCacheName)}
	if err := cache.store("claude", roster{CheckedAt: 1, Models: []rosterModel{{ID: "opus"}}}); err != nil {
		t.Fatal(err)
	}
	if err := cache.store("devin", roster{CheckedAt: 2, Models: []rosterModel{{ID: "swe"}}}); err != nil {
		t.Fatal(err)
	}
	loaded := cache.load()
	if loaded["claude"].Models[0].ID != "opus" || loaded["devin"].CheckedAt != 2 {
		t.Fatalf("cache = %+v, want both harnesses", loaded)
	}
	info, err := os.Stat(cache.path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %v, want 0600", info.Mode().Perm())
	}
	if err := os.WriteFile(cache.path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(cache.load()) != 0 {
		t.Fatal("a corrupt cache must be rediscovered, not trusted")
	}
}

func TestHarnessDetection(t *testing.T) {
	installed := func(names ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			if slices.Contains(names, name) {
				return "/bin/" + name, nil
			}
			return "", errors.New("not found")
		}
	}
	noEnv := func(string) string { return "" }
	all := supportedHarnesses()
	claude := all[0]
	if _, ok := claude.detect(installed("npx"), noEnv); ok {
		t.Fatal("Claude Code must not be offered when its CLI is missing")
	}
	command, ok := claude.detect(installed("claude", "npx"), noEnv)
	if !ok || command.path != "/bin/npx" || !slices.Equal(command.args, []string{"--yes", "@agentclientprotocol/claude-agent-acp"}) || !slices.Contains(command.env, "CLAUDE_CODE_EXECUTABLE=/bin/claude") {
		t.Fatalf("claude via npx = %+v", command)
	}
	if command, _ := claude.detect(installed("claude", "claude-agent-acp", "npx"), noEnv); command.path != "/bin/claude-agent-acp" {
		t.Fatalf("an installed adapter must be preferred, got %+v", command)
	}
	if _, ok := claude.detect(installed("claude"), noEnv); ok {
		t.Fatal("Claude Code without an adapter or npx cannot be started")
	}
	opencode := all[len(all)-1]
	if command, ok := opencode.detect(installed("opencode"), noEnv); !ok || !slices.Equal(command.args, []string{"acp"}) {
		t.Fatalf("opencode = %+v, %v", command, ok)
	}
	override := func(name string) string {
		if name == "OMPIG_ACP_OPENCODE" {
			return "custom-acp --flag"
		}
		return ""
	}
	if command, ok := opencode.detect(installed("custom-acp"), override); !ok || command.path != "/bin/custom-acp" || !slices.Equal(command.args, []string{"--flag"}) {
		t.Fatalf("override = %+v, %v", command, ok)
	}
}

func TestShouldDiscover(t *testing.T) {
	fresh := time.Now().UnixMilli()
	stale := time.Now().Add(-2 * discoveryTTL).UnixMilli()
	noEnv := func(string) string { return "" }
	offlineEnv := func(name string) string {
		if name == "PI_OFFLINE" {
			return "1"
		}
		return ""
	}
	forced := true
	cases := []struct {
		name    string
		request ai.RefreshModelsContext
		checked int64
		getenv  func(string) string
		want    bool
	}{
		{"fresh roster", ai.RefreshModelsContext{AllowNetwork: true}, fresh, noEnv, false},
		{"stale roster on a network refresh", ai.RefreshModelsContext{AllowNetwork: true}, stale, noEnv, true},
		{"stale roster on a local refresh", ai.RefreshModelsContext{}, stale, noEnv, false},
		{"forced refresh", ai.RefreshModelsContext{Force: &forced}, fresh, noEnv, true},
		{"offline", ai.RefreshModelsContext{AllowNetwork: true, Force: &forced}, stale, offlineEnv, false},
	}
	for _, tc := range cases {
		if got := shouldDiscover(tc.request, tc.checked, tc.getenv); got != tc.want {
			t.Errorf("%s: shouldDiscover = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPermissionChoice(t *testing.T) {
	options := []permissionOption{{OptionID: "deny", Kind: "reject_once"}, {OptionID: "always", Kind: "allow_always"}, {OptionID: "once", Kind: "allow_once"}}
	if id, ok := choosePermission(options); !ok || id != "once" {
		t.Fatalf("choice = %q, want a one-time grant", id)
	}
	if _, ok := choosePermission([]permissionOption{{OptionID: "deny", Kind: "reject_once"}}); ok {
		t.Fatal("a request without an allow option must be cancelled")
	}
	if _, ok := choosePermission([]permissionOption{{OptionID: "always", Kind: "allow_always"}}); ok {
		t.Fatal("permission fallback created a standing approval")
	}
}

func TestHarnessBaseEnvDropsCredentialMaterial(t *testing.T) {
	base := []string{
		"PATH=/bin",
		"HOME=/home/test",
		"HTTPS_PROXY=http://proxy.local",
		"OPENAI_API_KEY=secret",
		"GITHUB_TOKEN=secret",
		"AWS_SECRET_ACCESS_KEY=secret",
		"OMPIG_BROKER_TOKEN=secret",
		"ANTHROPIC_AUTH_TOKEN=secret",
	}
	env := harnessBaseEnv(base)
	joined := strings.Join(env, "\n")
	for _, want := range []string{"PATH=/bin", "HOME=/home/test", "HTTPS_PROXY=http://proxy.local"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ordinary environment %q missing from %v", want, env)
		}
	}
	for _, dropped := range []string{"OPENAI_API_KEY", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY", "OMPIG_BROKER_TOKEN", "ANTHROPIC_AUTH_TOKEN"} {
		if strings.Contains(joined, dropped+"=") {
			t.Fatalf("credential material %s reached harness environment %v", dropped, env)
		}
	}
}
