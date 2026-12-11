// Package acp bridges ompig-slim to coding-agent harnesses (Claude Code,
// Codex, Antigravity, Devin, OpenCode) over the Agent Client Protocol. Each
// installed harness becomes a provider whose models are the ones the harness
// offers to its signed-in account. The harness runs its own tools; the bridge
// reports them as pi tool calls so sessions, rendering and stats stay native.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

// discoveryTTL is how long a discovered roster is trusted before a network
// refresh starts the harness again. F5 in the model hub always rediscovers.
const discoveryTTL = 12 * time.Hour

// firstDiscoveryWait bounds how long the first session load on a machine
// waits for harnesses that were never discovered. Later loads never wait.
const firstDiscoveryWait = 10 * time.Second

// Manager owns the harness bridges for the life of the process.
type Manager struct {
	lifetime  func() context.Context
	cache     *rosterCache
	getenv    func(string) string
	once      sync.Once
	bridgesMu sync.RWMutex
	bridges   []*bridge
	providers []*ai.ModelsProvider
}

// NewManager creates the bridge owner. ctx bounds every harness process and
// discovery; agentDir holds the roster cache.
func NewManager(ctx context.Context, agentDir string, getenv func(string) string) *Manager {
	m := &Manager{lifetime: func() context.Context { return ctx }, cache: &rosterCache{path: filepath.Join(agentDir, rosterCacheName)}, getenv: getenv}
	registerArtifactHandlers(m)
	return m
}

// Providers returns one provider per installed harness, for registration on
// every model registry. Providers, rosters and processes are created once and
// shared by every session of the process.
func (m *Manager) Providers() []*ai.ModelsProvider {
	m.once.Do(m.start)
	return m.providers
}

// Extension registers the cards that draw harness tool calls.
func (m *Manager) Extension(api extension.API) error {
	if len(m.Providers()) > 0 {
		registerToolCards(api)
	}
	return nil
}

// start detects harnesses, restores their cached rosters and refreshes stale
// ones in the background.
func (m *Manager) start() {
	found, commands := detectInstalled()
	cached := m.cache.load()
	pending := []<-chan struct{}{}
	for i, h := range found {
		b := newBridge(h, commands[i], m.cache)
		m.bridgesMu.Lock()
		m.bridges = append(m.bridges, b)
		m.bridgesMu.Unlock()
		m.providers = append(m.providers, b.provider(m.getenv))
		known, ok := cached[h.id]
		if ok {
			b.setRoster(known)
		}
		if offline(m.getenv) || (ok && time.Since(time.UnixMilli(known.CheckedAt)) < discoveryTTL) {
			continue
		}
		done := b.discoverInBackground(m.lifetime())
		if !ok {
			pending = append(pending, done)
		}
	}
	if len(pending) == 0 {
		return
	}
	timer := time.NewTimer(firstDiscoveryWait)
	defer timer.Stop()
	for _, done := range pending {
		select {
		case <-done:
		case <-timer.C:
			return
		}
	}
}

func (m *Manager) bridgeFor(harnessID string) *bridge {
	m.bridgesMu.RLock()
	defer m.bridgesMu.RUnlock()
	for _, b := range m.bridges {
		if b.spec.id == harnessID {
			return b
		}
	}
	return nil
}

// Close stops discoveries and harness processes.
func (m *Manager) Close() error {
	var err error
	m.bridgesMu.RLock()
	bridges := append([]*bridge(nil), m.bridges...)
	m.bridgesMu.RUnlock()
	for _, b := range bridges {
		err = errors.Join(err, b.Close())
	}
	return err
}

func offline(getenv func(string) string) bool {
	for _, name := range []string{"PI_OFFLINE", "PIG_OFFLINE"} {
		if value := getenv(name); value != "" && value != "0" && value != "false" {
			return true
		}
	}
	return false
}

// shouldDiscover decides whether a runtime refresh starts the harness to read
// its roster: always when forced (F5), otherwise only for a stale roster on a
// network refresh. Offline mode never starts a harness for discovery.
func shouldDiscover(request ai.RefreshModelsContext, checkedAt int64, getenv func(string) string) bool {
	if offline(getenv) {
		return false
	}
	if request.Force != nil && *request.Force {
		return true
	}
	return request.AllowNetwork && time.Since(time.UnixMilli(checkedAt)) >= discoveryTTL
}

// placeholderAPIKey stands in for a credential: the harness signs itself in.
const placeholderAPIKey = "acp-harness-sign-in"

func (b *bridge) provider(getenv func(string) string) *ai.ModelsProvider {
	name := b.spec.name + " (ACP)"
	source := b.spec.name + " CLI sign-in"
	auth := ai.ProviderAuth{APIKey: &ai.APIKeyAuth{
		Name: source,
		Check: func(context.Context, ai.APIKeyAuthInput) (*ai.AuthCheck, error) {
			return &ai.AuthCheck{Type: ai.CredentialAPIKey, Source: source}, nil
		},
		// The harness authenticates itself; the key is a placeholder the
		// runtime requires to treat the provider as configured.
		Resolve: func(context.Context, ai.APIKeyAuthInput) (*ai.AuthResult, error) {
			return &ai.AuthResult{Auth: ai.ModelAuth{APIKey: placeholderAPIKey}, Source: source}, nil
		},
	}}
	if supportsAccountImport(b.spec.id) {
		auth.OAuth = &ai.OAuthAuth{
			Name:           b.spec.name + " imported account",
			IsSubscription: true,
			LoginLabel:     "Import current " + b.spec.name + " sign-in",
			Login:          b.login,
			// The harness owns refresh inside its isolated profile. The credential
			// row deliberately has no token or expiry for the core to refresh.
			Refresh: func(_ context.Context, credential ai.Credential) (ai.Credential, error) {
				return credential, nil
			},
			ToAuth: func(credential ai.Credential) (ai.ModelAuth, error) {
				if err := b.validateCredentialProfile(credential); err != nil {
					return ai.ModelAuth{}, err
				}
				return ai.ModelAuth{APIKey: placeholderAPIKey}, nil
			},
			Env: b.credentialEnv,
		}
	}
	provider := ai.CreateProvider(ai.CreateProviderOptions{
		ID:   b.providerID(),
		Name: &name,
		Auth: auth,
		API:  &ai.ProviderStreams{Stream: b.stream, StreamSimple: b.stream},
	})
	// The bridge owns the roster: the runtime reads it live, so a background
	// discovery is visible as soon as it lands.
	provider.GetModels = func() ([]*ai.Model, error) { return b.models(), nil }
	provider.GetAllModels = func() ([]ai.AnyModel, error) {
		models := b.models()
		all := make([]ai.AnyModel, len(models))
		for i, model := range models {
			all[i] = model
		}
		return all, nil
	}
	provider.RefreshModels = func(request ai.RefreshModelsContext) error {
		var discoverErr error
		if shouldDiscover(request, b.checkedAt(), getenv) {
			discoverErr = b.discoverNow(request.Signal)
		}
		// Publishing makes the runtime re-read the live roster, including one a
		// background discovery stored since the last refresh.
		_, err := request.Publish(ai.ModelsPublication{Update: func() {}})
		return errors.Join(discoverErr, err)
	}
	return provider
}

// registerToolCards lets the TUI draw harness tool calls with the built-in
// card renderers. The definitions are hidden: no model can call them, and the
// agent loop settles harness calls through the provider, never through them.
func registerToolCards(api extension.API) {
	for _, kind := range toolKinds() {
		name := toolName(kind)
		api.RegisterTool(extension.ToolDefinition{
			Name:             name,
			Label:            name,
			Description:      "A tool call made inside an ACP harness. It runs in the harness, never here.",
			Parameters:       json.RawMessage(`{"type":"object"}`),
			Exposure:         extension.ToolExposureHidden,
			BuiltInRenderers: builtInRenderer(kind),
			Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
				return extension.AgentToolResult{}, errors.New("harness tool calls run inside their ACP harness")
			},
		})
	}
}
