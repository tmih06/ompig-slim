package broker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"ompig-slim/internal/privatefs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/gofrs/flock"
)

// Client synchronizes local profile state, never model traffic. The mutex and
// filesystem lock serialize sibling sessions sharing the same local profile.
// conflict describes one document whose local and hosted edits diverged.
// Resolve must be called with either "local" or "hosted"; it completes the
// blocked synchronization attempt using a revision-checked write. "cancel"
// leaves both copies intact and ends the wait with an error.
type conflict struct {
	Name    string
	Local   []byte
	Hosted  []byte
	Resolve func(choice string) error
}

func (c conflict) ConflictName() string                { return c.Name }
func (c conflict) ResolveConflict(choice string) error { return c.Resolve(choice) }

type Client struct {
	base, token, dir string
	http             *http.Client
	conflicts        chan<- any
	mu               sync.Mutex

	snapshotMu   sync.Mutex
	snapshotData []vaultEntry
	snapshotAt   time.Time
	snapshotLoad bool

	// clock is nil in production; cache tests install a manual clock before use.
	clock func() time.Time

	accountsMu     sync.Mutex
	accountsFlight *accountMetadataFlight
	accountsData   []ai.CredentialAccountInfo
	accountsAt     time.Time
	accountsLoad   bool
	accountsGen    uint64
}

// accountMetadataFlight is one in-flight non-secret account metadata read.
// Its generation prevents a read that raced a successful mutation from
// repopulating the short-lived view with pre-mutation state.
type accountMetadataFlight struct {
	done       chan struct{}
	generation uint64
	accounts   []ai.CredentialAccountInfo
	err        error
}

// fileState records the common ancestor for preference document reconciliation.
type fileState struct {
	Remote string `json:"remote"`
	Local  string `json:"local"`
}

// openConnection loads the saved connection and opts the existing local profile into hosted storage. First connection
// adopts existing remote preferences (backing up local differences), or seeds an
// empty host. Provider configuration is copied unchanged: inference stays local.
// A preference failure returns the configured client alongside the error so its
// owner can retry; invalid connection configuration returns no client.
func openConnection(dir string) (*Client, error) {
	saved, err := loadConnection(dir)
	if err != nil {
		installFailedStore(dir, err)
		return nil, err
	}
	if saved.URL == "" {
		return nil, nil
	}
	c, err := newClient(dir, saved)
	if err != nil {
		installFailedStore(dir, err)
		return nil, err
	}
	// Install before any filesystem or network work can fail.
	installRemoteStore(c)
	if err = privatefs.EnsurePrivateDir(c.dir); err != nil {
		return nil, err
	}
	return c, nil
}

func connect(ctx context.Context, dir string) (*Client, error) {
	c, err := openConnection(dir)
	if err != nil || c == nil {
		return c, err
	}
	if err := c.syncFiles(ctx); err != nil {
		return c, err
	}
	return c, nil
}

const snapshotCacheTTL = time.Second

func (c *Client) now() time.Time {
	if c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

// snapshot returns a short-lived shared credential view. Holding the mutex
// across the request makes concurrent provider availability checks single-flight;
// the TTL also joins sequential checks in the same startup pass. Mutations
// invalidate the view, while the short bound preserves live broker semantics for
// changes made by another client. The returned slice is read-only: refreshes
// replace it rather than reusing its backing array.
func (c *Client) snapshot(ctx context.Context) ([]vaultEntry, error) {
	c.snapshotMu.Lock()
	defer c.snapshotMu.Unlock()
	if c.snapshotLoad && c.now().Sub(c.snapshotAt) < snapshotCacheTTL {
		return c.snapshotData, nil
	}
	var entries []vaultEntry
	if err := c.request(ctx, "GET", "/v1/snapshot", "", nil, &entries); err != nil {
		return nil, err
	}
	if err := reconcileSnapshotArtifacts(context.WithoutCancel(ctx), c.dir, entries); err != nil {
		return nil, err
	}
	c.snapshotData = entries
	c.snapshotAt = c.now()
	c.snapshotLoad = true
	return entries, nil
}

// reconcileSnapshotArtifacts lets credential owners remove machine-local files
// whose rows disappeared on another client. entries is authoritative because it
// is a successful complete snapshot; a failed or partial load never reaches it.
func reconcileSnapshotArtifacts(ctx context.Context, agentDir string, entries []vaultEntry) error {
	byProvider := map[string][]ai.Credential{}
	for _, entry := range entries {
		byProvider[entry.Info.ProviderID] = append(byProvider[entry.Info.ProviderID], entry.Credential)
	}
	// Broker rows are authoritative for authentication, but an explicit
	// migration deliberately leaves enabled local rows behind for recovery. Those
	// rows still own their machine-local credential artifacts, so artifact
	// reconciliation must use the union of both ownership views. If the recovery
	// database cannot be read, skip deletion entirely: a partial ownership view
	// must never remove live credential files.
	local, complete := localArtifactCredentials(ctx, agentDir)
	if !complete {
		return nil
	}
	for provider, credentials := range local {
		byProvider[provider] = append(byProvider[provider], credentials...)
	}
	return ai.ReconcileRegisteredCredentialArtifacts(ctx, agentDir, byProvider)
}

// localArtifactCredentials reads pre-existing enabled ACP rows from the local
// recovery vault without creating or migrating it. Broker-configured runtime
// authentication never reads these rows; this is only artifact ownership. Its
// boolean is false when the recovery view is incomplete, in which case the
// caller must not delete artifacts from a partial ownership view.
func localArtifactCredentials(ctx context.Context, agentDir string) (map[string][]ai.Credential, bool) {
	path := ai.SQLiteAuthPath(agentDir)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return map[string][]ai.Credential{}, true
		}
		return nil, false
	}
	store, err := ai.OpenReadOnlySQLiteAuthStorage(path)
	if err != nil {
		return nil, false
	}
	defer store.Close()
	accounts, err := store.ListAccounts(ctx)
	if err != nil {
		return nil, false
	}
	out := map[string][]ai.Credential{}
	for _, account := range accounts {
		if !ai.IsACPProvider(account.ProviderID) {
			continue
		}
		credential, err := store.ReadAccount(ctx, account.ProviderID, account.AccountKey)
		if err != nil {
			return nil, false
		}
		if credential != nil {
			out[account.ProviderID] = append(out[account.ProviderID], *credential)
		}
	}
	return out, true
}

// invalidateSnapshot prevents a successful local mutation from returning the
// pre-mutation credential view to the next caller.
func (c *Client) invalidateSnapshot() {
	c.snapshotMu.Lock()
	c.snapshotLoad = false
	c.snapshotData = nil
	c.snapshotMu.Unlock()
}

// invalidateAccountInfos prevents a successful local mutation from returning
// pre-mutation account metadata to the next caller.
func (c *Client) invalidateAccountInfos() {
	c.accountsMu.Lock()
	c.accountsLoad = false
	c.accountsData = nil
	c.accountsGen++
	c.accountsMu.Unlock()
}

// accountInfos shares one short-lived non-secret metadata view. The same
// one-second bound already applies to token-bearing credential snapshots;
// metadata uses it so startup's sequential catalog, availability and routing
// phases do not each pay another broker round trip. Local mutations invalidate
// the view immediately, while another client's change can be visible after at
// most one second. Every caller receives its own copy because account keys are
// mutable pointers.
func (c *Client) accountInfos(ctx context.Context) ([]ai.CredentialAccountInfo, error) {
	for {
		c.accountsMu.Lock()
		if c.accountsLoad && c.now().Sub(c.accountsAt) < snapshotCacheTTL {
			accounts := cloneAccountInfos(c.accountsData)
			c.accountsMu.Unlock()
			return accounts, nil
		}
		flight := c.accountsFlight
		leader := flight == nil
		if leader {
			flight = &accountMetadataFlight{done: make(chan struct{}), generation: c.accountsGen}
			c.accountsFlight = flight
		}
		c.accountsMu.Unlock()
		if leader {
			var accounts []ai.CredentialAccountInfo
			err := c.request(ctx, "GET", "/v1/accounts", "", nil, &accounts)
			flight.accounts = accounts
			flight.err = err
			c.accountsMu.Lock()
			if err == nil && flight.generation == c.accountsGen {
				c.accountsData = cloneAccountInfos(accounts)
				c.accountsAt = c.now()
				c.accountsLoad = true
			}
			if c.accountsFlight == flight {
				c.accountsFlight = nil
			}
			c.accountsMu.Unlock()
			close(flight.done)
			return cloneAccountInfos(accounts), err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for shared account metadata: %w", ctx.Err())
		case <-flight.done:
		}
		if flight.err == nil {
			return cloneAccountInfos(flight.accounts), nil
		}
		if ctx.Err() != nil || !errors.Is(flight.err, context.Canceled) && !errors.Is(flight.err, context.DeadlineExceeded) {
			return nil, flight.err
		}
	}
}

func cloneAccountInfos(accounts []ai.CredentialAccountInfo) []ai.CredentialAccountInfo {
	if accounts == nil {
		return nil
	}
	cloned := make([]ai.CredentialAccountInfo, len(accounts))
	for i, account := range accounts {
		cloned[i] = account
		if account.AccountKey != nil {
			key := *account.AccountKey
			cloned[i].AccountKey = &key
		}
	}
	return cloned
}

// request sends preference or vault operations with bounded response size and
// latency. It never follows redirects that could disclose bearer or credentials.
func (c *Client) request(ctx context.Context, method, path, revision string, body any, result any) error {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if revision != "" {
		req.Header.Set("If-Match", `"`+revision+`"`)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusPreconditionFailed {
		return errors.New("broker revision conflict")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("broker %s: HTTP %d", path, response.StatusCode)
	}
	if result != nil {
		dec := json.NewDecoder(io.LimitReader(response.Body, 12<<20))
		if err := dec.Decode(result); err != nil {
			return err
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			if err == nil {
				return errors.New("broker response contains multiple JSON values")
			}
			return err
		}
		return nil
	}
	// Drain the remaining body so the connection stays reusable; an unread body
	// would make net/http close it and cost every later reconcile a handshake.
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	return nil
}

// hashData is the revision for a document. A tombstone keeps the legacy hash
// of empty bytes, while a present empty file needs a distinct revision: sync
// must be able to tell deletion apart from zero-byte content.
func hashData(data []byte) string {
	if data != nil && len(data) == 0 {
		sum := sha256.Sum256(nil)
		return "empty:" + hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// sameDocument treats absence as distinct from a present empty file.
func sameDocument(a, b []byte) bool {
	return (a == nil) == (b == nil) && bytes.Equal(a, b)
}

// locked serializes profile operations across goroutines and local processes.
func (c *Client) locked(ctx context.Context, run func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	lock := flock.New(filepath.Join(c.dir, ".broker-sync.lock"))
	locked, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("profile sync lock unavailable")
	}
	defer lock.Unlock()
	return run()
}

// statePath separates synchronization ancestry for different hosted locations.
func (c *Client) statePath(name string) string {
	// Hash nested theme names to keep ancestry flat and within filename limits,
	// including first-adoption backups. Existing preference paths stay intact.
	if strings.HasPrefix(name, "themes/") {
		name = "theme-" + hashData([]byte(name))
	}
	return filepath.Join(c.dir, ".broker-sync-"+hashData([]byte(c.base))[:16]+"-"+name)
}

// loadState treats only a missing ancestry file as first connection. Corrupt
// ancestry must not silently turn an unsynced edit into an authoritative pull.
func (c *Client) loadState(name string) (fileState, bool, error) {
	var state fileState
	data, err := os.ReadFile(c.statePath(name))
	if os.IsNotExist(err) {
		return state, false, nil
	}
	if err != nil {
		return state, false, err
	}
	err = json.Unmarshal(data, &state)
	return state, true, err
}

// saveState publishes ancestry only after its corresponding data is persisted.
func (c *Client) saveState(name string, state fileState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return replaceFile(c.statePath(name), data)
}

// readLocal reads bounded regular files; symlinks are refused rather than
// reading secrets outside the opted-in profile through an unexpected link.
func readLocal(path string) ([]byte, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	var data []byte
	err := retryTransientFile(isTransientReadError, func() error {
		root, err := os.OpenRoot(dir)
		if errors.Is(err, os.ErrNotExist) {
			data = nil
			return nil
		}
		if err != nil {
			return err
		}
		defer root.Close()
		info, err := root.Lstat(base)
		if errors.Is(err, os.ErrNotExist) {
			data = nil
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > maxItemBytes {
			return fmt.Errorf("not a bounded regular profile file: %s", path)
		}
		raw, err := root.ReadFile(base)
		if errors.Is(err, os.ErrNotExist) {
			data = nil
			return nil
		}
		if err != nil {
			return err
		}
		data = raw
		return nil
	}, nil)
	return data, err
}

// syncFiles reconciles independent documents with CAS. Concurrent edits of the
// same file fail explicitly and leave both copies intact; unrelated files still
// reconcile. Deletions synchronize once a common ancestor has been recorded.
// Documents run concurrently under the same profile lock: their ancestry and
// paths are independent, so network RTT is paid once per phase, not per file.
// Theme discovery adds direct JSON files and remembered deletions to the fixed
// allowlist. Discovery failures do not prevent fixed documents from syncing.
// All failures are returned in file order after every document completes.
func (c *Client) syncFiles(ctx context.Context) error {
	_, err := c.syncFilesChanged(ctx)
	return err
}

// syncFilesChanged is syncFiles reporting whether this call replaced any local
// document, so a running session can re-read the configuration it already loaded.
// An idle poll and a document this client just uploaded both report false, which
// keeps a watcher from re-applying settings on every tick or echoing its own write.
//
// The documents are not named: a receiver re-reads every file it cares about from
// disk, so carrying names would only invite a caller to trust a stale list.
func (c *Client) syncFilesChanged(ctx context.Context) (changed bool, err error) {
	err = c.locked(ctx, func() error {
		themes, themeErr := c.themeFiles(ctx)
		names := append(append([]string(nil), sharedFiles()...), themes...)
		failures := make([]error, len(names)+1)
		if themeErr != nil {
			failures[len(names)] = fmt.Errorf("themes: %w", themeErr)
		}
		// Per-document flags: the workers own distinct indexes and the OR runs
		// after they are joined, so no flag is read while it is written.
		wrote := make([]bool, len(names))
		var workers sync.WaitGroup
		for i, name := range names {
			workers.Go(func() {
				if err := c.syncFile(ctx, name, &wrote[i]); err != nil {
					failures[i] = fmt.Errorf("%s: %w", name, err)
				}
			})
		}
		workers.Wait()
		changed = slices.Contains(wrote, true)
		return errors.Join(failures...)
	})
	return changed, err
}

// applyHostedDocument applies one hosted value locally; nil is a tombstone,
// not zero-byte content.
func applyHostedDocument(dir, name string, data []byte) error {
	if data == nil {
		path := filepath.Join(dir, name)
		err := os.Remove(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(path)
		if err := privatefs.SyncDir(parent); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &privatefs.DirectorySyncError{Dir: parent, Err: err}
		}
		return nil
	}
	return publishDocument(dir, name, data)
}

// syncFile reconciles one allowlisted document and persists its ancestry only
// after successful data writes. changed reports that the hosted document replaced
// the local file, which a running session must re-read; an upload or an idle
// reconcile leaves it false because the bytes on disk are already what this client
// wrote. The caller holds the cross-process profile lock.
func (c *Client) syncFile(ctx context.Context, name string, changed *bool) error {
	local, err := readLocal(filepath.Join(c.dir, name))
	if err != nil {
		return err
	}
	state, known, err := c.loadState(name)
	if err != nil {
		return err
	}
	var remote item
	if err = c.request(ctx, "GET", "/v1/items/"+url.PathEscape(name), "", nil, &remote); err != nil {
		return err
	}
	localHash := hashData(local)
	// The loaded ancestor is already durable; an idle poll must not
	// replace and fsync it again when neither side has changed.
	if known && localHash == state.Local && remote.Revision == state.Remote {
		return nil
	}
	if !known {
		switch {
		case remote.Data != nil && !sameDocument(local, remote.Data):
			if local != nil {
				if err = replaceFile(c.statePath(name+".backup"), local); err != nil {
					return err
				}
			}
			if err = publishDocument(c.dir, name, remote.Data); err != nil {
				if privatefs.IsDirectorySyncError(err) {
					*changed = true
				}
				return err
			}
			*changed = true
			local = remote.Data
		case remote.Data == nil && local != nil:
			if err = c.request(ctx, "PUT", "/v1/items/"+url.PathEscape(name), remote.Revision, item{Data: local}, nil); err != nil {
				return err
			}
			remote.Data = local
			remote.Revision = localHash
		case remote.Data != nil:
			// Matching bytes can be the visible half of a prior write whose directory
			// sync failed before ancestry was saved. Repeat that durability step before
			// trusting the bytes as the first ancestor.
			if err := privatefs.SyncDir(filepath.Dir(filepath.Join(c.dir, name))); err != nil {
				return fmt.Errorf("sync adopted document directory: %w", err)
			}
		}
	} else {
		localChanged := localHash != state.Local
		remoteChanged := remote.Revision != state.Remote
		if localChanged && remoteChanged && !sameDocument(local, remote.Data) {
			if c.conflicts == nil {
				return errors.New("sync conflict: local and hosted copies retained; reconcile them before retrying")
			}
			choice := make(chan string, 1)
			result := make(chan error, 1)
			select {
			case c.conflicts <- conflict{Name: name, Local: append([]byte(nil), local...), Hosted: append([]byte(nil), remote.Data...), Resolve: func(value string) error {
				select {
				case choice <- value:
				case <-ctx.Done():
					return context.Cause(ctx)
				}
				return <-result
			}}:
			case <-ctx.Done():
				return fmt.Errorf("deliver sync conflict: %w", context.Cause(ctx))
			}
			select {
			case value := <-choice:
				var resolutionErr error
				switch value {
				case "local":
					resolutionErr = c.request(ctx, "PUT", "/v1/items/"+url.PathEscape(name), remote.Revision, item{Data: local}, nil)
					if resolutionErr == nil {
						remote.Data, remote.Revision = local, localHash
					}
				case "hosted":
					resolutionErr = applyHostedDocument(c.dir, name, remote.Data)
					if resolutionErr == nil || privatefs.IsDirectorySyncError(resolutionErr) {
						local = remote.Data
						*changed = true
					}
				case "cancel":
					resolutionErr = errors.New("sync conflict resolution cancelled")
				default:
					resolutionErr = errors.New("invalid sync conflict choice")
				}
				result <- resolutionErr
				if resolutionErr != nil {
					return resolutionErr
				}
				return c.saveState(name, fileState{Remote: remote.Revision, Local: hashData(local)})
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}
		if localChanged && !sameDocument(local, remote.Data) {
			if err = c.request(ctx, "PUT", "/v1/items/"+url.PathEscape(name), remote.Revision, item{Data: local}, nil); err != nil {
				return err
			}
			remote.Data = local
			remote.Revision = localHash
		} else if remoteChanged {
			err = applyHostedDocument(c.dir, name, remote.Data)
			if privatefs.IsDirectorySyncError(err) {
				*changed = true
			}
			if err != nil {
				return err
			}
			*changed = true
			local = remote.Data
		}
	}
	return c.saveState(name, fileState{Remote: remote.Revision, Local: hashData(local)})
}

// runSyncChanged periodically reconciles preferences between local requests,
// reporting a poll that replaced documents on disk to notify before report sees
// that poll's error. Only a poll that rewrote a local file notifies: an idle tick
// and this client's own upload leave the bytes already what they were, and
// notifying on every tick would re-apply settings five seconds at a time.
//
// Report receives each poll's result (nil on success), without secrets, and is
// never called after return. Runtime settings/catalog reload behavior remains
// PiG's own: a new session/startup always sees the synchronized files, and a
// running session re-reads them through the notification.
func (c *Client) runSyncChanged(ctx context.Context, report func(error), notify func()) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			changed, err := c.syncFilesChanged(ctx)
			if notify != nil && changed {
				notify()
			}
			report(err)
		}
	}
}

// warmReadViews starts the non-secret metadata and credential snapshot reads
// together. Startup consumes whichever view succeeds; errors only clear state,
// so the first authoritative caller can retry with its own context.
func (c *Client) warmReadViews(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, err := c.snapshot(ctx); err != nil {
			c.invalidateSnapshot()
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := c.accountInfos(ctx); err != nil {
			c.invalidateAccountInfos()
		}
	}()
	wg.Wait()
}

// Start wires preference reconciliation and an idempotent exit flush into the
// CLI. A configured but unavailable broker leaves credential access remote-only:
// the CLI can repair the connection, but must not silently use a local vault.
// Recoverable preference/network failures keep retrying until shutdown; invalid
// bootstrap configuration has no usable client and requires repair and restart.
//
// notify reports a poll that replaced profile documents on disk, so the caller
// can have a running session re-read its configuration; without it a model role
// assigned on another machine is on disk and invisible to the session that
// loaded the old copy. It runs on the synchronization worker, never after the
// returned finish completed, and is a signal rather than a payload: the receiver
// re-reads from disk, so a coalesced signal costs one redundant read and never a
// lost change. It must not block for long, because the poll that produced it is
// still holding the profile lock. Nil leaves the worker with nothing to report.
func Start(ctx context.Context, dir string, stderr io.Writer, notify func(), conflicts ...chan<- any) (finish func() error, err error) {
	client, err := openConnection(dir)
	if err != nil {
		fmt.Fprintln(stderr, "profile sync inactive:", err)
	}
	if client == nil {
		return nil, nil
	}
	// Only the worker writes synced. The exit flush reads it after joining the
	// worker, preserving repair-command exit status until initial sync succeeds.
	synced := false
	background, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Warm credential and metadata views alongside the initial document
		// reconciliation. Independent hosted reads pay latency in parallel rather
		// than turning weak-network startup into a relay of round trips.
		warmDone := make(chan struct{})
		go func() {
			defer close(warmDone)
			client.warmReadViews(background)
		}()
		// Reconcile the initial documents alongside early CLI startup instead of
		// blocking process launch on one hosted round trip. A rewrite still uses
		// the normal notification signal, whose buffered startup channel survives
		// until the session installs its receiver.
		changed, initialErr := client.syncFilesChanged(background)
		<-warmDone
		// Startup and shutdown have no interactive owner that can answer a
		// conflict. Resolution is armed only for the lifetime of background polls.
		if len(conflicts) > 0 {
			client.conflicts = conflicts[0]
		}
		if changed && notify != nil {
			notify()
		}
		if initialErr == nil {
			synced = true
		} else {
			fmt.Fprintln(stderr, "profile sync pending (will retry):", initialErr)
		}
		last := ""
		client.runSyncChanged(background, func(err error) {
			if err == nil {
				synced = true
				last = ""
				return
			}
			if text := err.Error(); text != last {
				fmt.Fprintln(stderr, "profile sync:", text)
				last = text
			}
		}, notify)
	}()
	var once sync.Once
	var finalErr error
	return func() error {
		once.Do(func() {
			stop()
			<-done
			client.conflicts = nil
			flush, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := client.syncFiles(flush); synced {
				finalErr = err
			}
		})
		return finalErr
	}, nil
}
