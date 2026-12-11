package codingagent

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/configvalue"
	"github.com/MichaelKinsy/PiG/tui"
)

// hubCatalogItem widens typed runtime catalogs into display-only browser rows.
// Image/classifier descriptors never masquerade as executable chat models.
func hubCatalogItem(model ai.AnyModel) tui.ModelSelectorItem {
	item := tui.ModelSelectorItem{Provider: model.ProviderID(), ID: model.ModelID(), Kind: string(model.ModelType())}
	if model.ModelType() != ai.ModelTypeChat {
		if source := ai.OMPCatalogModel(model.ProviderID(), model.ModelID()); source != nil {
			item.Name = source.DisplayName
			item.Kind = string(source.ModelType())
			item.Model = source
			return item
		}
	}
	switch typed := model.(type) {
	case *ai.Model:
		item.Name = typed.DisplayName
		item.Model = typed
	case *ai.ImageModel:
		item.Name = typed.Name
		item.Model = &ai.Model{ID: typed.ID, DisplayName: typed.Name, ProviderMeta: ai.ProviderMetadata{ProviderID: typed.Provider}, Input: typed.Input}
	case *ai.ClassifierModel:
		item.Name = typed.Name
		item.Kind = "judge"
		item.Model = &ai.Model{ID: typed.ID, DisplayName: typed.Name, ProviderMeta: ai.ProviderMetadata{ProviderID: typed.Provider}, Input: typed.Input, Capabilities: ai.ModelCapabilities{ContextWindow: typed.ContextWindow}}
	}
	return item
}

// hubCatalogItems composes each visible provider exactly once for an overlay
// snapshot. Auth and account membership are checked once per provider, without
// resolving credentials or contacting endpoints. All retains locked-provider
// rows for login previews; available retains account filters for chat but not
// other kinds. Both lists share immutable model data, not mutable slice storage.
func (r *ModelRegistry) hubCatalogItems(ctx context.Context, disabled []string) (available, all []tui.ModelSelectorItem) {
	providers := []string{}
	for _, provider := range r.BrowserProviderIDs() {
		if !slices.Contains(disabled, provider) {
			providers = append(providers, provider)
		}
	}
	rows := make([][]ai.AnyModel, len(providers))
	// Catalog decoding is CPU-bound but allocation-heavy; cap fan-out so a wide
	// machine cannot multiply the transient heap faster than the parse time falls.
	workerCount := min(len(providers), max(1, min(runtime.GOMAXPROCS(0), 8)))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				if ctx.Err() == nil {
					rows[index] = r.GetProviderAllModelData(providers[index])
				}
			}
		}()
	}
send:
	for index := range providers {
		select {
		case jobs <- index:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, nil
	}
	available = []tui.ModelSelectorItem{}
	all = []tui.ModelSelectorItem{}
	for providerIndex, provider := range providers {
		configured := r.HasConfiguredAuthSnapshot(provider)
		var filter func(string) bool
		for _, model := range rows[providerIndex] {
			item := hubCatalogItem(model)
			all = append(all, item)
			if tui.ModelItemKind(item) == "chat" {
				if configured && !devinEffortLane(item) {
					if filter == nil {
						filter = r.publishedAccountModelFilter(provider)
					}
					if filter(item.ID) {
						available = append(available, item)
					}
				}
			} else if configured || ai.OMPKeylessCatalog(provider) {
				available = append(available, item)
			}
		}
	}
	return available, all
}

// devinEffortLane reports whether an item is a Devin wire effort/service lane
// (swe-2-medium, gpt-6-sol-high-priority). Lanes stay selectable by id and in
// the full catalog, but the logical family models the roster collapses to —
// swe-2, swe-2-fast — are what the picker lists once per family.
func devinEffortLane(item tui.ModelSelectorItem) bool {
	model := item.Model
	if model == nil || model.ProviderMeta.Compat == nil {
		return false
	}
	_, marked := model.ProviderMeta.Compat.Extra["effortLane"]
	return marked
}

// hubAutoRefresh is a process-lifetime once guard, consumed only when a debounce
// actually starts. Separate registries do not share catalogs or credential state.
var hubAutoRefresh sync.Map

// hubRefreshJob lives on the main loop. force requests coalesce into one follow-up
// credential refresh while an ordinary catalog request is already in flight.
type hubRefreshJob struct {
	timer          *time.Timer
	running, force bool
	callbacks      []func([]tui.ModelSelectorItem, []tui.ModelSelectorItem, error)
}

// hubRefreshQueue owns refreshes only for one overlay lifetime. Timers and workers
// publish through runOnMain; cancellation prevents writes into a disposed hub.
type hubRefreshQueue struct {
	m              *InteractiveMode
	ctx            context.Context
	registry       *ModelRegistry
	available, all func() []tui.ModelSelectorItem
	compose        func() ([]tui.ModelSelectorItem, []tui.ModelSelectorItem)
	publish        func([]tui.ModelSelectorItem, []tui.ModelSelectorItem)
	jobs           map[string]*hubRefreshJob
}

// newHubRefreshQueue binds cached snapshots without starting I/O during rendering.
func newHubRefreshQueue(m *InteractiveMode, ctx context.Context, r *ModelRegistry, available, all func() []tui.ModelSelectorItem, compose func() ([]tui.ModelSelectorItem, []tui.ModelSelectorItem), publish func([]tui.ModelSelectorItem, []tui.ModelSelectorItem)) *hubRefreshQueue {
	return &hubRefreshQueue{m: m, ctx: ctx, registry: r, available: available, all: all, compose: compose, publish: publish, jobs: map[string]*hubRefreshJob{}}
}

// request debounces hover for 120 ms, deduplicates once-per-process automatic
// requests, and upgrades F5 to a forced refresh even while an earlier fetch runs.
func (q *hubRefreshQueue) request(provider string, force bool, finish func([]tui.ModelSelectorItem, []tui.ModelSelectorItem, error)) {
	if q.ctx.Err() != nil {
		return
	}
	key := struct {
		r *ModelRegistry
		p string
	}{q.registry, provider}
	job := q.jobs[provider]
	if job != nil {
		job.callbacks = append(job.callbacks, finish)
		if force {
			job.force = true
			if job.timer != nil {
				job.timer.Stop()
				job.timer = nil
				q.start(provider, job, true)
			}
		}
		return
	}
	if !force && provider != "" {
		if _, seen := hubAutoRefresh.Load(key); seen {
			finish(q.available(), q.all(), nil)
			return
		}
	}
	job = &hubRefreshJob{force: force, callbacks: []func([]tui.ModelSelectorItem, []tui.ModelSelectorItem, error){finish}}
	q.jobs[provider] = job
	if provider == "" || force {
		q.start(provider, job, force)
		return
	}
	job.timer = time.AfterFunc(120*time.Millisecond, func() { q.m.runOnMain(q.ctx, func() { job.timer = nil; q.start(provider, job, false) }) })
}

// invalidateModelCredentialCommands implements explicit F5 credential refresh.
// Values are copied under registry lock; command invalidation and credential-store
// reads happen outside it. No helper runs until ordinary auth resolution needs it.
func (r *ModelRegistry) invalidateModelCredentialCommands(ctx context.Context, provider string) {
	values := []string{}
	r.mu.RLock()
	if r.config != nil {
		for id, config := range r.config.Providers {
			if provider != "" && provider != id {
				continue
			}
			values = append(values, config.APIKey)
			for _, header := range config.Headers {
				if header != nil {
					values = append(values, *header)
				}
			}
		}
	}
	r.mu.RUnlock()
	if provider != "" {
		if credential, err := r.ReadCredential(ctx, provider); err == nil && credential != nil {
			values = append(values, credential.Key)
		}
	}
	for _, value := range values {
		configvalue.Invalidate(value)
	}
}

// cancelScheduledExcept cancels hover-only debounces when navigation leaves a
// provider. Explicit forced work and in-flight requests continue to settle.
func (q *hubRefreshQueue) cancelScheduledExcept(keep string) {
	for provider, job := range q.jobs {
		if provider == keep || job.timer == nil || job.force {
			continue
		}
		job.timer.Stop()
		delete(q.jobs, provider)
		for _, finish := range job.callbacks {
			finish(nil, nil, nil)
		}
	}
}

// start performs registry discovery off-loop and atomically publishes snapshots
// on completion. Queued forced refreshes outlive navigation, not overlay closure.
func (q *hubRefreshQueue) start(provider string, job *hubRefreshJob, force bool) {
	if q.ctx.Err() != nil || q.jobs[provider] != job {
		return
	}
	job.running = true
	job.force = false
	hubAutoRefresh.Store(struct {
		r *ModelRegistry
		p string
	}{q.registry, provider}, true)
	q.m.backgroundTasks.Go(func() {
		ctx, cancel := context.WithTimeout(q.ctx, 15*time.Second)
		defer cancel()
		options := CatalogRefreshOptions{AllowNetwork: ModelNetworkEnabled(), Force: new(force)}
		if provider != "" {
			options.Providers = []string{provider}
		}
		if force {
			q.registry.invalidateModelCredentialCommands(ctx, provider)
		}
		q.registry.refreshContext(ctx, options.Providers)
		result := q.registry.RefreshCatalogs(ctx, options)
		var err error
		if warning := modelCatalogRefreshError(result, ctx.Err()); warning != "" {
			err = fmt.Errorf("%s", warning)
		}
		models, all := q.compose()
		q.m.runOnMain(q.ctx, func() {
			if job.force {
				q.start(provider, job, true)
				return
			}
			delete(q.jobs, provider)
			q.publish(models, all)
			for _, finish := range job.callbacks {
				finish(models, all, err)
			}
			q.m.tuiInst.RequestRender()
		})
	})
}
