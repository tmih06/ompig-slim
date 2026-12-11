// Services, Runtime, and Session form the public embedding API. Services owns
// shared configuration and credentials. Runtime creates and owns sessions. A
// Session owns one mutable conversation and its JSONL transcript.
//
// This follows upstream Pi's AgentSessionServices, AgentSessionRuntime, and
// AgentSession responsibilities while using Go ownership and error semantics.
package coding

// Ports packages/coding-agent/src/core/sdk.ts (createAgentSession's default settingsManager).

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/internal/stackprime"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/resolvepath"
	"github.com/MichaelKinsy/PiG/tui"
)

// Settings is the merged user-settings view. Global settings are overlaid by
// project settings. The alias keeps the embedding API identical to the runtime
// representation.
type Settings = icodingagent.Settings

// QuietStartup is the quiet startup setting (re-exported alias): true hides all startup output, "header" keeps only the startup header.
type QuietStartup = icodingagent.QuietStartup

// Quiet startup values.
const (
	QuietStartupFalse  = icodingagent.QuietStartupFalse
	QuietStartupTrue   = icodingagent.QuietStartupTrue
	QuietStartupHeader = icodingagent.QuietStartupHeader
)

// SettingsManager is the live settings reader (re-exported alias). Use
// Services.Settings() to obtain the merged Settings; use
// Services.SettingsManager() if you need to call Reload() or watch for
// project-level changes.
type SettingsManager = icodingagent.SettingsManager

// ModelRegistry is the extension-facing synchronous facade over model lookup
// and the one Services-owned ModelRuntime.
type ModelRegistry struct {
	*icodingagent.ModelRegistry
	runtime *ModelRuntime
}

// Services is the lowest-level dependency container: auth storage,
// settings manager, and model registry. One Services instance is
// typically constructed per-process and shared by every Runtime/Session.
//
// Services is intentionally narrow. Anything that needs the auth file
// path, the merged settings, or model lookup goes through this type.
// Anything specific to a single conversation (history, tools, hooks)
// belongs on Session, not Services.
type AgentSessionServices struct {
	cwd          string
	agentDir     string
	credentials  ai.CredentialStore
	settings     *icodingagent.SettingsManager
	settingsOnce sync.Once
	registry     *ModelRegistry
	modelRuntime *ModelRuntime

	// Keep the deterministic provider's counters across request-level model reconstruction.
	testFauxProvider func() (ai.Provider, error)

	// sharedRuntime marks a ModelRuntime owned by the caller: Close leaves it running.
	sharedRuntime bool
	// ownedCredentials is the credential store this Services opened itself (the agent directory's
	// agent.db). Close closes it exactly once; a caller-supplied or shared store stays open.
	ownedCredentials    ai.CredentialStore
	closeCredentials    sync.Once
	resourceLoader      *DefaultResourceLoader
	sharedLoader        bool
	extensionFlagValues []ExtensionFlagValue
	// appliedExtensionFlagValues are the values ApplyExtensionFlagValues accepted, which extensions read with getFlag.
	appliedExtensionFlagValues map[string]any
	diagnostics                []AgentSessionRuntimeDiagnostic
}

// ExtensionFlagValue is one entry of [CreateAgentSessionServicesOptions.ExtensionFlagValues]: the value of --Name, a bool or a string.
type ExtensionFlagValue struct {
	Name  string
	Value any
}

// AgentSessionRuntimeDiagnostic is a startup problem found while creating Services (upstream AgentSessionRuntimeDiagnostic).
type AgentSessionRuntimeDiagnostic = icodingagent.AgentSessionRuntimeDiagnostic

// CreateAgentSessionServicesOptions configures CreateAgentSessionServices. All fields are optional;
// empty values resolve to sensible defaults (current working directory,
// $PIG_HOME/agent or ~/.pig/agent).
type CreateAgentSessionServicesOptions struct {
	// CWD is the project directory used to discover per-project
	// settings (.pig/settings.json) and to anchor session storage.
	// Empty uses SessionManager.GetCwd when supplied, otherwise os.Getwd().
	CWD string

	// SessionManager supplies the CWD default when CWD is empty. It remains caller-owned; SessionOptions selects the log used by a Session.
	SessionManager *SessionManager

	// AgentDir is the global pig config directory (typically
	// ~/.pig/agent). Empty → DefaultAgentDir().
	AgentDir string

	// ProjectTrusted controls whether project-local settings are loaded. nil
	// preserves the SDK default of trusted project settings.
	ProjectTrusted *bool

	// SettingsManager supplies caller-owned file or memory settings instead of loading settings files.
	SettingsManager *SettingsManager

	// ModelRuntime shares a caller-owned runtime instead of creating one over AgentDir; the Services then use its
	// registry and credentials and never close it. Upstream CreateAgentSessionServicesOptions.modelRuntime.
	ModelRuntime *ModelRuntime

	// ModelRuntimeSignal bounds the model catalog restore and the first availability refresh of the runtime the Services
	// create; nil never cancels. Upstream CreateAgentSessionServicesOptions.modelRuntimeSignal (an AbortSignal).
	ModelRuntimeSignal context.Context

	// DeferInitialAvailabilityRefresh moves the first full availability projection to registry-owned background work.
	// CLI startup uses it because startup model selection performs its own provider-scoped live auth check; the default
	// preserves CreateAgentSessionServices' synchronous readiness contract.
	DeferInitialAvailabilityRefresh bool

	// RegistryReady, when set, runs after the registry has its credential store
	// and before stored dynamic catalogs restore. It must return without blocking;
	// startup uses it to overlap independent extension subprocess preparation with
	// catalog restoration.
	RegistryReady func(registry *icodingagent.ModelRegistry, settings *SettingsManager)

	// ExtensionFlagValues are the CLI values for extension flags in command-line order (a JavaScript Map keeps insertion order,
	// and the order shows in diagnostics): true for a boolean flag, a string for a string flag.
	// [Services.ApplyExtensionFlagValues] validates them against the loaded extensions.
	// Upstream CreateAgentSessionServicesOptions.extensionFlagValues (Map<string, boolean | string>).
	ExtensionFlagValues []ExtensionFlagValue

	// ResourceLoaderOptions configure the Services' resource loader; its CWD, AgentDir and SettingsManager are the
	// Services' own. Upstream CreateAgentSessionServicesOptions.resourceLoaderOptions
	// (Omit<DefaultResourceLoaderOptions, "cwd" | "agentDir" | "settingsManager">). Nil leaves the resource loader to
	// the Session, which builds a default one.
	ResourceLoaderOptions *DefaultResourceLoaderOptions

	// ResourceLoader is a caller-owned, already reloaded resource loader the Services use as their own instead of building one; Close does not close it. Upstream createAgentSession's `resourceLoader` option. It takes precedence over ResourceLoaderOptions.
	ResourceLoader *DefaultResourceLoader

	// ResourceLoaderReloadOptions are the options of the Services' first resource reload. Upstream
	// CreateAgentSessionServicesOptions.resourceLoaderReloadOptions. Nil or empty reloads without resolving trust.
	ResourceLoaderReloadOptions *ResourceLoaderReloadOptions
}

// CreateAgentSessionServices constructs a Services container. Failure modes:
//
//   - cannot resolve CWD when none provided → wrapped os.Getwd error
//   - auth.json directory cannot be created/read → wrapped error
//
// Settings and registry constructors never fail; they fall back to
// defaults if their backing files are missing or malformed. The caller owns
// Services.Close; a Runtime or Session supplied with these Services does not close them.
func CreateAgentSessionServices(opts CreateAgentSessionServicesOptions) (*AgentSessionServices, error) {
	cwd := opts.CWD
	if cwd == "" && opts.SessionManager != nil {
		cwd = opts.SessionManager.GetCwd()
	}
	// agent-session-services.ts:138-139: `resolvePath(options.cwd)` and `options.agentDir ? resolvePath(options.agentDir) : getAgentDir()`. An empty cwd resolves to the process directory.
	cwd, err := resolvepath.Resolve(cwd, "")
	if err != nil {
		return nil, fmt.Errorf("coding.CreateAgentSessionServices: resolve cwd: %w", err)
	}

	agentDir := opts.AgentDir
	if agentDir == "" && opts.ModelRuntime != nil {
		agentDir = opts.ModelRuntime.services.agentDir
	}
	if agentDir == "" {
		agentDir = icodingagent.AgentDir()
	} else if agentDir, err = resolvepath.Resolve(agentDir, ""); err != nil {
		return nil, fmt.Errorf("coding.CreateAgentSessionServices: resolve agent directory: %w", err)
	}
	signal := opts.ModelRuntimeSignal
	if signal == nil {
		signal = context.Background()
	}

	projectTrusted := true
	if opts.ProjectTrusted != nil {
		projectTrusted = *opts.ProjectTrusted
	}
	// Ports packages/coding-agent/src/core/agent-session-services.ts:147.
	sm := opts.SettingsManager
	if sm == nil {
		sm = icodingagent.NewSettingsManagerWithOptions(cwd, agentDir, icodingagent.SettingsManagerCreateOptions{ProjectTrusted: opts.ProjectTrusted})
	} else if opts.ProjectTrusted != nil {
		sm.SetProjectTrusted(projectTrusted)
	}

	var services *AgentSessionServices
	if shared := opts.ModelRuntime; shared != nil {
		// agent-session-services.ts:140: `options.modelRuntime ?? ModelRuntime.create(...)`.
		services = &AgentSessionServices{
			cwd: cwd, agentDir: agentDir,
			credentials: shared.services.credentials,
			settings:    sm, registry: shared.services.registry, modelRuntime: shared,
			testFauxProvider: shared.services.testFauxProvider, sharedRuntime: true,
		}
	} else {
		// Registry restoration and credential opening are independent. Join
		// both before wiring providers so no task escapes Services creation.
		var reg *icodingagent.ModelRegistry
		var prepare sync.WaitGroup
		prepare.Go(func() { reg = icodingagent.NewModelRegistry(agentDir) })
		credentials, err := ai.OpenCredentialStore(agentDir)
		prepare.Wait()
		if err != nil {
			return nil, fmt.Errorf("coding.CreateAgentSessionServices: open auth storage at %s: %w", ai.SQLiteAuthPath(agentDir), err)
		}
		reg.SetCredentialStore(credentials)
		if opts.RegistryReady != nil {
			opts.RegistryReady(reg, sm)
		}
		// Mirrors ModelRuntime.create: restore stored dynamic catalogs (Radius)
		// without network access. Network refreshes run from the modes.
		reg.RefreshCatalogs(signal, icodingagent.CatalogRefreshOptions{})
		services, err = newConfiguredServices(cwd, agentDir, credentials, sm, reg)
		if err != nil {
			closeOwnedCredentials(credentials)
			return nil, err
		}
		services.ownedCredentials = credentials
		if opts.DeferInitialAvailabilityRefresh {
			services.Registry().StartModelTask(signal, func(ctx context.Context) {
				_ = services.ModelRuntime().queueAvailabilityRefresh(ctx)
			})
		} else {
			_ = services.ModelRuntime().queueAvailabilityRefresh(signal)
		}
	}
	services.extensionFlagValues = opts.ExtensionFlagValues
	if opts.ResourceLoader != nil {
		services.resourceLoader, services.sharedLoader = opts.ResourceLoader, true
		services.applyLoadedExtensions(signal)
		return services, nil
	}
	if opts.ResourceLoaderOptions != nil || opts.ResourceLoaderReloadOptions != nil {
		loaderOptions := DefaultResourceLoaderOptions{}
		if opts.ResourceLoaderOptions != nil {
			loaderOptions = *opts.ResourceLoaderOptions
		}
		loaderOptions.CWD, loaderOptions.AgentDir, loaderOptions.SettingsManager = cwd, agentDir, sm
		services.resourceLoader = NewDefaultResourceLoader(loaderOptions)
		var reload ResourceLoaderReloadOptions
		if opts.ResourceLoaderReloadOptions != nil {
			reload = *opts.ResourceLoaderReloadOptions
		}
		if err := services.resourceLoader.ReloadWith(signal, reload); err != nil {
			services.Close()
			return nil, fmt.Errorf("coding.CreateAgentSessionServices: reload resources: %w", err)
		}
		services.applyLoadedExtensions(signal)
	}
	return services, nil
}

func newConfiguredServices(cwd, agentDir string, credentials ai.CredentialStore, sm *icodingagent.SettingsManager, reg *icodingagent.ModelRegistry) (*AgentSessionServices, error) {
	services := &AgentSessionServices{
		cwd:              cwd,
		agentDir:         agentDir,
		credentials:      credentials,
		settings:         sm,
		registry:         &ModelRegistry{ModelRegistry: reg},
		testFauxProvider: sync.OnceValues(newTestFauxProvider),
	}
	modelRuntime, err := NewModelRuntime(services)
	if err != nil {
		return nil, err
	}
	services.modelRuntime = modelRuntime
	services.registry = NewModelRegistry(modelRuntime)
	if TestFauxProviderEnabled() {
		if err := registerHarnessTestFaux(reg); err != nil {
			return nil, err
		}
	}
	reg.SetAvailabilityRefresh(func(ctx context.Context, providers []string) ai.ModelsRefreshResult {
		return modelRuntime.refreshAvailability(ctx, ai.ModelsRefreshOptions{Providers: providers}, ai.ModelsRefreshResult{})
	})
	reg.SetAvailabilitySnapshot(modelRuntime.configuredInSnapshot, modelRuntime.authStatusSnapshot, modelRuntime.availableModelInSnapshot, modelRuntime.syncRegistration)
	return services, nil
}

// Close stops the Extension Host of the resource loader's default extension load (the loaded extensions stop), stops admission of model background work, cancels its lifetime, and drains admitted tasks. It closes the credential store this Services opened itself, exactly once, and leaves caller-owned credential and catalog storage open. Call it after Sessions finish and outside model callbacks.
func (s *AgentSessionServices) Close() {
	if s == nil {
		return
	}
	if s.resourceLoader != nil && !s.sharedLoader {
		s.resourceLoader.Close()
	}
	if s.registry != nil && !s.sharedRuntime {
		s.registry.CloseModelTasks()
	}
	s.closeCredentials.Do(func() { closeOwnedCredentials(s.ownedCredentials) })
}

// closeOwnedCredentials closes a store Services opened, if it holds one.
func closeOwnedCredentials(store ai.CredentialStore) {
	if closer, ok := store.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}

// ResourceLoader returns the loader created from CreateAgentSessionServicesOptions.ResourceLoaderOptions, already reloaded, or nil when
// none was requested (a Session then builds a default loader). Upstream AgentSessionServices.resourceLoader.
func (s *AgentSessionServices) ResourceLoader() *DefaultResourceLoader { return s.resourceLoader }

// Diagnostics are the problems found while creating the Services and applying extension flags. Upstream
// AgentSessionServices.diagnostics.
func (s *AgentSessionServices) Diagnostics() []AgentSessionRuntimeDiagnostic {
	return slices.Clone(s.diagnostics)
}

// CWD returns the working directory this Services container was
// constructed with.
func (s *AgentSessionServices) CWD() string { return s.cwd }

// AgentDir returns the global agent config directory (typically
// ~/.pig/agent or $PIG_HOME/agent).
func (s *AgentSessionServices) AgentDir() string { return s.agentDir }

// Auth returns the credential storage the Services use: the multi-account SQLite store (agent.db)
// over the agent directory, or the caller-supplied store. It is never nil on a constructed
// Services; the concrete *ai.SQLiteAuthStorage also satisfies ai.AccountCredentialStore.
func (s *AgentSessionServices) Auth() ai.CredentialStore { return s.credentials }

// Credentials returns the credential store backing model authentication: the multi-account SQLite
// store over the agent directory, or the CredentialStore passed to CreateModelRuntime.
func (s *AgentSessionServices) Credentials() ai.CredentialStore { return s.credentials }

// Settings returns the currently merged settings (global ⊕ project).
// This is a snapshot; call Settings() again to pick up changes after
// settings files are edited externally.
func (s *AgentSessionServices) Settings() Settings { return s.settings.Get() }

// SettingsManager returns the underlying live settings reader, useful
// when callers need to call Reload() or inspect global vs project
// layers separately.
func (s *AgentSessionServices) SettingsManager() *SettingsManager { return s.settings }

// ensureSettings loads the settings files of a Services built around a bare ModelRuntime, as upstream's createAgentSession does when no settingsManager is given (sdk.ts: `options.settingsManager ?? SettingsManager.create(cwd, agentDir)`).
func (s *AgentSessionServices) ensureSettings() {
	s.settingsOnce.Do(func() {
		if s.settings == nil {
			cwd := s.cwd
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			s.settings = icodingagent.NewSettingsManager(cwd, s.agentDir)
		}
	})
}

// Registry returns the model registry. Use Registry().Resolve(provider,
// model) to obtain a ModelEntry with credentials resolved through
// configvalue (env vars and !cmd shell prefixes).
func (s *AgentSessionServices) Registry() *ModelRegistry { return s.registry }

// ModelRuntime returns the one runtime shared by every Session and extension
// registry facade created from these Services.
func (s *AgentSessionServices) ModelRuntime() *ModelRuntime { return s.modelRuntime }

// DefaultAgentDir is Pi's getAgentDir: the global agent config directory the pig binary uses. PIG_CODING_AGENT_DIR (PI_CODING_AGENT_DIR when
// PIG_USE_PI_DIRS=1) names it with a leading tilde expanded; this harness always uses Pi dirs, so otherwise it is ~/.pi/agent regardless of PIG_HOME
// (PIG_HOME names library assets under [ConfigRoot], not the shared agent profile).
func DefaultAgentDir() string {
	return icodingagent.DefaultAgentDir()
}

// ConfigRoot returns the shared Pi/OMP configuration root used for staged SDKs,
// settings, credentials, and session state. It is exported so a small
// pre-start command can prepare embedded assets without entering the full CLI.
func ConfigRoot() string { return icodingagent.ConfigRoot() }

// ResolveConfigRoot is [ConfigRoot] with the resolution failure returned
// instead of panicked, for embedders that start before the CLI's recovery
// zone and must degrade instead of dying.
func ResolveConfigRoot() (string, error) { return icodingagent.ResolveConfigRoot() }

// IsNewerVersion reports whether candidate is a newer package version than
// current, using the runtime's package-version comparison. It exists so an
// embedder's own updater compares releases exactly as the bundled updater
// does instead of carrying a copy that drifts.
func IsNewerVersion(candidate, current string) bool {
	return icodingagent.IsNewerPackageVersion(candidate, current)
}

// StartupMark returns the two lines of the product mark the startup header draws: "OM" plus Pi's mark and the cyan
// "in GO", closed by the "-slim" tag. mode selects the color depth, so a caller renders in the same mode the header
// will use (tui.GetTerminalColorMode) and a caller writing to a pipe strips the escapes for its plain form.
//
// It exists for renderers outside the runtime that must spell the brand — `ompig-slim update` prints the mark before
// replacing the executable — so the art has one owner instead of a copy that drifts.
func StartupMark(mode tui.TerminalColorMode) (top, bottom string) {
	return icodingagent.StartupMark(mode)
}

// ErrNoServices is returned by APIs that require a Services instance
// when the caller passed nil.
var ErrNoServices = errors.New("coding: nil Services")

// ModelRuntime is the mode-independent model execution path owned by Services
// and shared by every Session and extension ModelRegistry facade.
type ModelRuntime struct {
	modelNetworkEnabled bool
	services            *AgentSessionServices
	availability        modelAvailability
	virtuals            virtualModelStore
	prepare             func(context.Context, *ai.Model, ai.StreamOptions) (*ai.Model, ai.Provider, ai.StreamOptions, error)
}

// NewModelRuntime constructs a runtime backed by services model configuration
// and credentials.
func NewModelRuntime(services *AgentSessionServices) (*ModelRuntime, error) {
	if services == nil {
		return nil, ErrNoServices
	}
	runtime := &ModelRuntime{services: services, modelNetworkEnabled: icodingagent.ModelNetworkEnabled()}
	runtime.prepare = runtime.prepareRequest
	services.Registry().SetAPIStream(runtime.builtinStream)
	runtime.availability = modelAvailability{
		providerSeq:     make(map[string]uint64),
		listCredentials: services.Registry().ListCredentials,
		readCredential:  services.Registry().ReadCredential,
		getAvailable:    runtime.loadAvailableModels,
	}
	return runtime, nil
}

// Close cancels and drains the Services-owned model task group. It also gives callers of CreateModelRuntime an explicit lifetime endpoint; Session Runtime.Close does not close caller-supplied Services.
func (runtime *ModelRuntime) Close() {
	if runtime != nil {
		runtime.services.Close()
	}
}

// startBackground schedules maintenance under the same owner used by availability siblings.
func (runtime *ModelRuntime) startBackground(work func(context.Context)) bool {
	return runtime.services.Registry().StartModelTask(context.Background(), work)
}

// RuntimeProviderIDs lists the composed provider IDs in catalog order, including providers of only virtual models.
// Startup uses the order to filter providers before materializing any provider's catalog.
func (runtime *ModelRuntime) RuntimeProviderIDs() []string {
	if runtime == nil || runtime.services == nil {
		return nil
	}
	return runtime.providerOrder()
}

// GetModels returns metadata snapshots for the complete static and explicitly registered model catalog, or only the given provider's models.
func (runtime *ModelRuntime) GetModels(providerID ...string) []*ai.Model {
	if runtime == nil || runtime.services == nil {
		return nil
	}
	var models []*ai.Model
	if len(providerID) == 0 {
		models = runtime.services.Registry().GetAllModelData()
	} else {
		// A provider-scoped read must not decode every other provider's generated
		// catalog only to discard it after composition.
		models = runtime.services.Registry().GetProviderModelData(providerID[0])
	}
	for i, model := range models {
		models[i] = runtime.bindCatalogModel(model)
	}
	models = runtime.virtuals.overlay(models)
	if len(providerID) == 0 {
		return models
	}
	return slices.DeleteFunc(models, func(model *ai.Model) bool { return model.ProviderMeta.ProviderID != providerID[0] })
}

// runtimeModels lists GetModels() as resolver models without building a plain bundled catalog's models: such a model's BuildNativeModel
// builds the bound model GetModels lists.
func (runtime *ModelRuntime) runtimeModels() []icodingagent.RuntimeModel {
	if runtime == nil || runtime.services == nil {
		return nil
	}
	sources := runtime.services.Registry().GetAllModelDataSources()
	models := make([]icodingagent.RuntimeModel, 0, len(sources))
	for _, source := range sources {
		generated := source.Generated
		if generated == nil {
			models = append(models, runtimeModelOf(runtime.bindCatalogModel(source.Model)))
			continue
		}
		// A catalog entry's model reasons when the entry does (ToCapabilities reports a MaxThinking only for a reasoning entry).
		models = append(models, icodingagent.RuntimeModel{
			Provider:         generated.Provider,
			ID:               generated.ID,
			Name:             generated.DisplayName,
			Reasoning:        generated.Reasoning,
			Headers:          ai.ProviderHeadersFromStrings(generated.Headers),
			BuildNativeModel: func() *ai.Model { return runtime.bindCatalogModel(generated.ToModel()) },
		})
	}
	return overlayVirtualModels(&runtime.virtuals, models, func(model icodingagent.RuntimeModel) (string, string) { return model.Provider, model.ID }, runtimeModelOf)
}

// GetModel returns a registered model by exact provider and model ID without synthesizing unknown identities.
func (runtime *ModelRuntime) GetModel(providerID, modelID string) *ai.Model {
	if runtime == nil || runtime.services == nil || providerID == "" || modelID == "" {
		return nil
	}
	if model := runtime.virtuals.model(providerID, modelID); model != nil {
		return model
	}
	if model := runtime.services.Registry().GetProviderModelDataByID(providerID, modelID); model != nil {
		return runtime.bindCatalogModel(model)
	}
	return nil
}

// CheckAuth checks the provider's current authentication contract.
func (runtime *ModelRuntime) CheckAuth(ctx context.Context, providerID string) (*ai.AuthCheck, error) {
	// A provider of only virtual models needs no credentials. upstream: model-runtime.ts:953-958.
	if runtime.virtuals.onlyVirtual(providerID, runtime.providerDefined) {
		return &ai.AuthCheck{Type: ai.CredentialAPIKey, Source: "virtual"}, nil
	}
	runtime.services.Registry().StartRegistrationRefresh(ctx)
	return runtime.services.Registry().CheckRegistryAuth(ctx, providerID)
}

// SetChangeListener replaces the callback invoked after committed registry changes and returns a draining detach function.
func (runtime *ModelRuntime) SetChangeListener(listener func()) func() {
	if runtime == nil || runtime.services == nil {
		return func() {}
	}
	return runtime.services.Registry().SetChangeListener(listener)
}

// Stream returns immediately. Context normalization happens before asynchronous setup. Setup failures are errors; provider cancellation is aborted, and an established stream owns its terminal event.
func (runtime *ModelRuntime) Stream(ctx context.Context, model *ai.Model, request ai.Context, options ai.StreamOptions) *ai.AssistantMessageEventStream {
	if err := assertChat(model); err != nil {
		return runtime.failedStream(model, err)
	}
	if model != nil && registryOwnsModelBackend(model.Provider) && runtime.services.Registry().GetProvider(model.ProviderMeta.ProviderID) != nil {
		return runtime.services.Registry().NativeModels().Stream(ctx, model, request, options)
	}
	transcript := ai.NormalizeContext(request)
	outer := ai.NewAssistantMessageEventStream()
	ctx = outer.ObservationContext(ctx)
	go runtime.start(ctx, model, transcript, options, outer, false)
	return outer
}

// Complete returns the exact terminal pointer produced by Stream.Result.
func (runtime *ModelRuntime) Complete(ctx context.Context, model *ai.Model, request ai.Context, options ai.StreamOptions) *ai.AssistantMessage {
	return runtime.Stream(ctx, model, request, options).Result()
}

// StreamSimple shares normalization and auth preparation with Stream; options is optional, as in pi-ai. Native and caller-owned callbacks receive source options; only registry-built stock API leaves lower simple options.
func (runtime *ModelRuntime) StreamSimple(ctx context.Context, model *ai.Model, request ai.Context, options ...ai.StreamOptions) *ai.AssistantMessageEventStream {
	var selected ai.StreamOptions
	if len(options) > 0 {
		selected = options[0]
	}
	if err := assertChat(model); err != nil {
		return runtime.failedStream(model, err)
	}
	if IsVirtualModel(model) {
		return runtime.streamVirtual(ctx, model, request, selected)
	}
	if model != nil && registryOwnsModelBackend(model.Provider) && runtime.services.Registry().GetProvider(model.ProviderMeta.ProviderID) != nil {
		return runtime.services.Registry().NativeModels().StreamSimple(ctx, model, request, selected)
	}
	transcript := ai.NormalizeContext(request)
	outer := ai.NewAssistantMessageEventStream()
	ctx = outer.ObservationContext(ctx)
	go runtime.start(ctx, model, transcript, selected, outer, true)
	return outer
}

// CompleteSimple returns the exact terminal pointer produced by StreamSimple.
func (runtime *ModelRuntime) CompleteSimple(ctx context.Context, model *ai.Model, request ai.Context, options ...ai.StreamOptions) *ai.AssistantMessage {
	return runtime.StreamSimple(ctx, model, request, options...).Result()
}

func (runtime *ModelRuntime) start(ctx context.Context, model *ai.Model, transcript ai.TranscriptContext, options ai.StreamOptions, outer *ai.AssistantMessageEventStream, simple bool) {
	stackprime.Prime()
	if ctx == nil {
		runtime.fail(ctx, outer, model, fmt.Errorf("model runtime: nil context"))
		return
	}
	if router := runtime.accountRouter(); router.Pooled() {
		runtime.startRouted(ctx, outer, router, model, transcript, options, simple)
		return
	}
	preparedModel, provider, preparedOptions, err := runtime.prepare(ctx, model, options)
	if err != nil {
		failureCtx := ctx
		if !extension.ModelStreamRequestFromContext(ctx).API {
			failureCtx = context.WithoutCancel(ctx)
		}
		runtime.fail(failureCtx, outer, model, err)
		return
	}
	apiRequest := extension.ModelStreamRequestFromContext(ctx).API
	if apiRequest {
		defer func() { _ = provider.Close() }()
	}
	if ctx.Err() != nil && runtime.knowsProvider(preparedModel, provider) {
		// Pi races auth resolution with the request signal (resolve.ts raceWithAbortSignal) inside lazyStream's setup, so a request cancelled before its provider starts is a setup rejection: reason "error" with the signal's reason, as prepare failures are reported above.
		failureCtx := ctx
		if !apiRequest {
			failureCtx = context.WithoutCancel(ctx)
		}
		runtime.fail(failureCtx, outer, preparedModel, ai.AbortReason(ctx))
		return
	}
	provider, preparedOptions = prepareStreamProvider(preparedModel, provider, transcript, preparedOptions, simple)
	// Pi lazy.ts:48-60 `setup().then((inner) => forwardStream(outer, inner))`: the provider stream is created and the forwarder registered in one continuation, with one reaction between them. A provider that has its response buffered queues its whole run behind that continuation; creating the stream outside it lets the response finish before the forwarder reads its first event.
	if err := ai.RunStreamContinuation(ctx, func(observation *ai.StreamObservation) error {
		ctx := observation.Context(ctx)
		inner, err := provider.Stream(ctx, transcript, preparedOptions)
		if err != nil {
			return err
		}
		if inner == nil {
			return fmt.Errorf("model runtime: provider %q returned a nil stream", provider.ID())
		}
		observation.Yield()
		// Pi lazy.ts:forwardStream drains the provider's iterator and awaits its result without observing a partial snapshot.
		return outer.ForwardStream(ctx, inner)
	}); err != nil {
		runtime.fail(ctx, outer, preparedModel, err)
	}
}

// accountRouter is the registry's request-local account router, or nil without services.
func (runtime *ModelRuntime) accountRouter() *ai.AccountRouter {
	if runtime == nil || runtime.services == nil {
		return nil
	}
	return runtime.services.Registry().AccountRouter()
}

// startRouted runs one request through the account pool: each candidate account opens its own
// prepared attempt, so a rejection retried on a sibling account happens before any content
// escapes to the consumer (model-runtime.ts stream, over prepareRequest).
func (runtime *ModelRuntime) startRouted(ctx context.Context, outer *ai.AssistantMessageEventStream, router *ai.AccountRouter, model *ai.Model, transcript ai.TranscriptContext, options ai.StreamOptions, simple bool) {
	routed := router.StreamRoutes(ctx, model, ai.AccountRouteRequest{SessionID: options.SessionID, APIKeySet: options.APIKey != "" || options.APIKeySet}, func(attemptCtx context.Context, selection ai.AccountSelection, observe ai.AccountObserve, forceOAuthRefresh bool) (*ai.AssistantMessageEventStream, error) {
		return runtime.openAttempt(attemptCtx, model, transcript, options, simple, selection, observe, forceOAuthRefresh)
	})
	if err := ai.RunStreamContinuation(ctx, func(observation *ai.StreamObservation) error {
		return outer.ForwardStream(observation.Context(ctx), routed)
	}); err != nil {
		runtime.fail(ctx, outer, model, err)
	}
}

// openAttempt prepares and starts one account's attempt. The returned stream is the provider's
// own stream; the caller owns draining it.
func (runtime *ModelRuntime) openAttempt(ctx context.Context, model *ai.Model, transcript ai.TranscriptContext, options ai.StreamOptions, simple bool, selection ai.AccountSelection, observe ai.AccountObserve, forceOAuthRefresh bool) (*ai.AssistantMessageEventStream, error) {
	ctx = ai.WithAccountSelection(ctx, selection, forceOAuthRefresh)
	options.OnResponse = ai.ObserveOnResponse(options.OnResponse, observe)
	preparedModel, provider, preparedOptions, err := runtime.prepare(ctx, model, options)
	if err != nil {
		return nil, err
	}
	apiRequest := extension.ModelStreamRequestFromContext(ctx).API
	provider, preparedOptions = prepareStreamProvider(preparedModel, provider, transcript, preparedOptions, simple)
	inner, err := provider.Stream(ctx, transcript, preparedOptions)
	if err != nil {
		return nil, err
	}
	if inner == nil {
		return nil, fmt.Errorf("model runtime: provider %q returned a nil stream", provider.ID())
	}
	if apiRequest {
		// An API-request attempt owns its provider; close it when its stream settles.
		go func() {
			inner.Result()
			_ = provider.Close()
		}()
	}
	return inner, nil
}

// prepareStreamProvider applies simple-mode options and the registry's stream
// wrappers identically for routed and unpooled attempts. It does not start a
// stream: each caller retains its continuation boundary and provider lifetime.
// Native providers receive the mode directly; registered callbacks keep their
// source options, while stock API leaves lower reasoning and token limits.
func prepareStreamProvider(model *ai.Model, provider ai.Provider, transcript ai.TranscriptContext, options ai.StreamOptions, simple bool) (ai.Provider, ai.StreamOptions) {
	leaf := provider
	attributed, registryBuilt := leaf.(*requestOptionsProvider)
	if registryBuilt {
		leaf = attributed.Provider
	}
	_, registeredCallback := leaf.(*registeredStreamProvider)
	if native, ok := leaf.(*nativeModelProvider); ok {
		native.simple = simple
	} else if simple && registryBuilt && model.ProviderMeta.API != ai.APIPiMessages {
		// pi-messages.ts (:432-444) sends the caller's options; other stock
		// APIs use the same lowering as direct registry-built simple streams.
		options = attributed.SimpleStreamOptions(model, transcript, options)
	}
	if registryBuilt {
		if !registeredCallback {
			provider = &apiStreamProvider{Provider: provider, model: model}
		}
		provider = &composedStreamProvider{Provider: provider, model: model}
	}
	return provider, options
}

// knowsProvider reports whether Pi's Models would resolve auth for the model's provider. A caller-owned provider the runtime does not know is Pi's
// compat path (registerFauxProvider and compat.complete): no auth resolution rejects an aborted request, the provider reports it as aborted.
func (runtime *ModelRuntime) knowsProvider(model *ai.Model, provider ai.Provider) bool {
	if _, registryBuilt := provider.(*requestOptionsProvider); registryBuilt {
		return true
	}
	id := model.ProviderMeta.ProviderID
	if id == "" && provider != nil {
		id = provider.ID()
	}
	return runtime.GetProvider(id) != nil
}

func (runtime *ModelRuntime) prepareRequest(ctx context.Context, model *ai.Model, options ai.StreamOptions) (*ai.Model, ai.Provider, ai.StreamOptions, error) {
	if model == nil {
		return nil, nil, ai.StreamOptions{}, fmt.Errorf("model runtime: model is nil")
	}
	if extension.ModelStreamRequestFromContext(ctx).API {
		return runtime.prepareAPIRequest(ctx, model, options)
	}
	providerID := model.ProviderMeta.ProviderID
	if providerID == "" && model.Provider != nil {
		providerID = model.Provider.ID()
	}
	if providerID == "" || model.Provider == nil {
		return nil, nil, ai.StreamOptions{}, fmt.Errorf("unknown provider: %s", providerID)
	}

	if native := runtime.services.Registry().NativeProvider(providerID); native != nil && registryOwnsModelBackend(model.Provider) {
		return runtime.prepareNativeRequest(ctx, model, options, native)
	}
	requestModel := model
	provider := model.Provider
	configuredHeaders := model.ProviderMeta.Headers
	var resolvedEnv map[string]string
	var nativeAuth *ai.AuthResult
	// Native Go providers expose Pi's auth property through Auth().
	if native, ok := provider.(interface{ Auth() ai.ProviderAuth }); ok {
		// The attempt's account selection, when the pool routed this request, resolves that
		// account instead of the provider's selected one.
		overrides := ai.ApplyAccountRequest(ctx, ai.AuthResolutionOverrides{Env: options.Env})
		if options.APIKey != "" {
			overrides.APIKey = &options.APIKey
		}
		resolved, err := ai.ResolveProviderAuth(ctx, providerID, native.Auth(), runtime.services.Credentials(), ai.DefaultProviderAuthContext(), overrides)
		if err != nil {
			return nil, nil, ai.StreamOptions{}, err
		}
		if resolved == nil || (resolved.Auth.APIKey == "" && resolved.Auth.Headers == nil) {
			return nil, nil, ai.StreamOptions{}, &modelRuntimeAuthMissingError{provider: providerID}
		}
		nativeAuth = resolved
		resolvedEnv = resolved.Env
		if resolved.Auth.BaseURL != "" {
			cloned := *model
			cloned.ProviderMeta.BaseURL = resolved.Auth.BaseURL
			requestModel = &cloned
		}
	} else if model.ProviderMeta.ProviderID != "" && registryOwnsModelBackend(provider) {
		// The attempt's account selection, when the pool routed this request, resolves that
		// account instead of the provider's selected one.
		overrides := ai.ApplyAccountRequest(ctx, ai.AuthResolutionOverrides{Env: options.Env})
		if options.APIKey != "" {
			overrides.APIKey = &options.APIKey
		}
		registry := runtime.services.Registry()
		if refreshed := runtime.GetModel(providerID, model.ID); refreshed != nil {
			if route := ai.ModelUpstreamRoute(model); route != "" {
				var err error
				refreshed, err = ai.WithModelUpstreamRoute(refreshed, route)
				if err != nil {
					return nil, nil, ai.StreamOptions{}, err
				}
			}
			requestModel = refreshed
		}
		auth, err := registry.ResolveRegistryModelAuth(ctx, requestModel, overrides)
		if err != nil {
			return nil, nil, ai.StreamOptions{}, err
		}
		if auth == nil {
			if options.APIKey == "" && modelRuntimeRequiresAuth(providerID) && registry.GetProvider(providerID) == nil && !registry.ModelRegistry.HasConfiguredAuth(providerID) {
				return nil, nil, ai.StreamOptions{}, &modelRuntimeAuthMissingError{provider: providerID}
			}
			resolved, err := buildModel(providerID+"/"+model.ID, runtime.services, options.APIKey)
			if err != nil {
				return nil, nil, ai.StreamOptions{}, err
			}
			requestModel, provider = resolved, resolved.Provider
			configuredHeaders = resolved.ProviderMeta.Headers
		} else {
			nativeAuth = new(*auth)
			nativeAuth.Auth.Headers = registry.RequestAuthHeaders(requestModel, auth.Auth.Headers)
			resolvedEnv = auth.Env
			entry := icodingagent.NativeModelEntry(requestModel)
			entry.Headers = nil // Auth resolution has already assembled model and provider headers.
			entry.Env = auth.Env
			entry.Insecure = registry.ProviderInsecure(providerID)
			if auth.Auth.BaseURL != "" {
				entry.BaseURL = auth.Auth.BaseURL
				copy := *requestModel
				copy.ProviderMeta.BaseURL = auth.Auth.BaseURL
				requestModel = &copy
			}
			provider, err = buildProviderForEntry(providerID, model.ID, requestModel.ProviderMeta.API, entry, runtime.services, auth.Auth.APIKey, auth.Auth.APIKey == "", false)
			if err != nil {
				return nil, nil, ai.StreamOptions{}, err
			}
			provider = newRequestOptionsProvider(provider, providerID, nil)
			configuredHeaders = nil
		}
	}

	prepared := options
	prepared.APIKey = ""
	// The selected model can enable reasoning for a custom ID even when the provider's fallback catalog entry does not.
	prepared.IsReasoning = options.IsReasoning || model.ProviderMeta.Reasoning || (model.Capabilities.MaxThinking != "") || requestModel.ProviderMeta.Reasoning || (requestModel.Capabilities.MaxThinking != "")
	prepared.ModelCost = requestModel.CostRates()
	prepared.Headers = mergeRuntimeHeaders(configuredHeaders, options.Headers)
	if nativeAuth != nil {
		prepared.APIKey = nativeAuth.Auth.APIKey
		prepared.Headers = ai.MergeProviderHeaders(nativeAuth.Auth.Headers, prepared.Headers)
	}
	prepared.Headers = withOpenCodeSessionHeaders(providerID, requestModel.ProviderMeta.BaseURL, options.SessionID, prepared.Headers)
	if options.TransformHeaders != nil {
		transformed, err := options.TransformHeaders(ctx, maps.Clone(prepared.Headers))
		if err != nil {
			return nil, nil, ai.StreamOptions{}, err
		}
		prepared.Headers = transformed
	}
	prepared.TransformHeaders = nil
	if len(resolvedEnv) > 0 || len(options.Env) > 0 {
		prepared.Env = make(ai.ProviderEnv, len(resolvedEnv)+len(options.Env))
		maps.Copy(prepared.Env, resolvedEnv)
		maps.Copy(prepared.Env, options.Env)
	}
	return requestModel, provider, prepared, nil
}

type modelRuntimeAuthMissingError struct{ provider string }

func (e *modelRuntimeAuthMissingError) Error() string {
	return "provider is not configured: " + e.provider
}

func mergeRuntimeHeaders(base map[string]string, override ai.ProviderHeaders) ai.ProviderHeaders {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	merged := ai.ProviderHeadersFromStrings(base)
	if merged == nil {
		merged = make(ai.ProviderHeaders)
	}
	for name, value := range override {
		for existing := range merged {
			if strings.EqualFold(existing, name) {
				delete(merged, existing)
			}
		}
		merged[name] = value
	}
	return merged
}

// modelRuntimeRequiresAuth reports whether a provider without a registered auth contract needs configured auth. Amazon Bedrock needs it: its upstream auth (amazon-bedrock.ts bedrockAuth.resolve) requires a stored key or an AWS env signal.
func modelRuntimeRequiresAuth(providerID string) bool {
	switch providerID {
	case "ollama":
		return false
	default:
		return true
	}
}

func (runtime *ModelRuntime) fail(ctx context.Context, stream *ai.AssistantMessageEventStream, model *ai.Model, err error) {
	reason := ai.StopReasonError
	if ctx != nil && ctx.Err() != nil {
		reason = ai.StopReasonAborted
	}
	// lazy.ts createSetupErrorMessage builds the message with errorMessage before timestamp; the session file keeps that order.
	message := &ai.AssistantMessage{
		Content:              []ai.AssistantContentBlock{},
		StopReason:           reason,
		ErrorMessage:         err.Error(),
		ErrorBeforeTimestamp: true,
		Timestamp:            time.Now().UnixMilli(),
	}
	if model != nil {
		message.API = model.ProviderMeta.API
		message.Provider = model.ProviderMeta.ProviderID
		if message.Provider == "" && model.Provider != nil {
			message.Provider = model.Provider.ID()
		}
		message.Model = model.ID
	}
	_ = stream.Push(ai.ErrorEvent{Reason: reason, Error: message})
}

// registerHarnessTestFaux registers the provider Pi's parity harness registers from an extension (test/parity/testdata/test-faux-provider.ts): one provider
// with a configured key, so it is an available provider of the model snapshot as there, and every consumer of that snapshot (the footer's provider count,
// the selectors, the model lists) sees what Pi's sees. The faux stream itself is built in (buildProviderForEntry).
func registerHarnessTestFaux(reg *icodingagent.ModelRegistry) error {
	return reg.RegisterExtensionProvider("test-faux", extension.ProviderConfig{
		BaseURL: "http://localhost:0",
		APIKey:  "unused",
		API:     "test-faux",
		Models: []extension.ProviderModelConfig{{
			ID: "faux-1", Name: "Test Faux", API: "test-faux", Provider: "test-faux", BaseURL: "http://localhost:0",
			Input: []string{"text", "image"}, ContextWindow: ai.TestFauxContextWindow, MaxTokens: ai.TestFauxMaxTokens,
		}},
	})
}
