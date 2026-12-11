package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// accountProcessRetirer stops live harness processes for one account before
// its machine-local files disappear.
type accountProcessRetirer func(accountKey string) error

// RegisterArtifactHandlers installs file-only artifact cleanup before the
// broker performs startup reconciliation. At that point no harness process can
// be running in this process, so there is nothing process-local to retire; a
// Manager replaces these registrations with process-aware ones when created.
func RegisterArtifactHandlers() {
	registerArtifactHandlers(nil)
}

// registerArtifactHandlers connects credential lifecycle events to the
// machine-local profiles this manager launches. Registration is explicit rather
// than package initialization: artifact deletion is product behavior owned by
// the running ACP integration.
func registerArtifactHandlers(m *Manager) {
	for _, harnessID := range []string{harnessClaude, harnessAgy} {
		providerID := ai.ACPProviderPrefix + harnessID
		ai.RegisterCredentialArtifactCleaner(providerID, func(ctx context.Context, agentDir string, credential ai.Credential) error {
			return cleanupAccountProfile(ctx, agentDir, credential, processRetirer(m, agentDir, harnessID))
		})
		ai.RegisterCredentialArtifactReconciler(providerID, func(ctx context.Context, agentDir string, credentials []ai.Credential) error {
			return reconcileAccountProfiles(ctx, agentDir, harnessID, credentials, processRetirer(m, agentDir, harnessID))
		})
		ai.RegisterCredentialArtifactCommitter(providerID, commitAccountProfile)
		ai.RegisterCredentialArtifactRollbacker(providerID, func(ctx context.Context, agentDir string, credential ai.Credential) error {
			return rollbackAccountProfile(ctx, agentDir, credential, processRetirer(m, agentDir, harnessID))
		})
	}
}

// processRetirer scopes process retirement to the agent directory the manager
// owns. Another agent dir may use the same credential store implementation but
// must never stop this manager's processes.
func processRetirer(m *Manager, agentDir, harnessID string) accountProcessRetirer {
	if m == nil || m.cache == nil || filepath.Clean(filepath.Dir(m.cache.path)) != filepath.Clean(agentDir) {
		return nil
	}
	return func(accountKey string) error {
		if b := m.bridgeFor(harnessID); b != nil {
			return b.retireAccount(accountKey)
		}
		return nil
	}
}

// ReconcileLocalArtifacts compares machine-local profiles with the local
// credential vault. It must run only when no broker is configured: a broker
// snapshot is authoritative in that mode and reconciles after every successful
// fetch, while the stale local SQLite file is not.
func ReconcileLocalArtifacts(ctx context.Context, agentDir string) (resultErr error) {
	if _, err := os.Stat(profileRoot(agentDir)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	store, err := ai.OpenLocalCredentialStore(agentDir)
	if err != nil {
		return fmt.Errorf("acp: open local credential store for artifact reconciliation: %w", err)
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()
	accounts, err := store.ListAccounts(ctx)
	if err != nil {
		return fmt.Errorf("acp: list local credentials for artifact reconciliation: %w", err)
	}
	byProvider := map[string][]ai.Credential{}
	for _, account := range accounts {
		if !ai.IsACPProvider(account.ProviderID) {
			continue
		}
		credential, err := store.ReadAccount(ctx, account.ProviderID, account.AccountKey)
		if err != nil {
			return fmt.Errorf("acp: read local credential for artifact reconciliation: %w", err)
		}
		if credential != nil {
			byProvider[account.ProviderID] = append(byProvider[account.ProviderID], *credential)
		}
	}
	if err := ai.ReconcileRegisteredCredentialArtifacts(ctx, agentDir, byProvider); err != nil {
		return fmt.Errorf("acp: local artifact reconciliation: %w", err)
	}
	return nil
}

// cleanupAccountProfile removes the private harness profile copy when its
// credential is retired. The copy contains live harness-native tokens, so it
// must not survive logout as an invisible second credential store.
func cleanupAccountProfile(ctx context.Context, agentDir string, credential ai.Credential, retire accountProcessRetirer) error {
	if err := context.Cause(ctx); err != nil {
		return fmt.Errorf("acp artifact cleanup: %w", err)
	}
	profile := profileForCredential(agentDir, credential)
	if profile.dir == "" {
		return nil
	}
	// Stop the harness before removing its files: a live process can otherwise
	// refresh its token and recreate the very credential file logout removed.
	var retireErr error
	if retire != nil {
		retireErr = retire(profile.key)
	}
	removeErr := removeProfileArtifact(agentDir, profile.rel)
	if removeErr != nil {
		removeErr = fmt.Errorf("acp: remove account profile: %w", removeErr)
	}
	if err := errors.Join(retireErr, removeErr); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return fmt.Errorf("acp artifact cleanup: %w", err)
	}
	return nil
}

func readAccountProfileState(dir string) (accountProfileState, error) {
	data, err := readProfileFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return accountProfileState{}, err
	}
	var state accountProfileState
	if err := json.Unmarshal(data, &state); err != nil {
		return accountProfileState{}, fmt.Errorf("acp: parse account profile state: %w", err)
	}
	return state, nil
}

// rollbackAccountProfile abandons an import whose credential row was never
// committed. A re-import restores the artifact it replaced; a first import
// removes the incomplete copy so no invisible live credential bundle remains.
func rollbackAccountProfile(ctx context.Context, agentDir string, credential ai.Credential, retire accountProcessRetirer) error {
	if err := context.Cause(ctx); err != nil {
		return fmt.Errorf("acp artifact rollback: %w", err)
	}
	profile := profileForCredential(agentDir, credential)
	if profile.dir == "" {
		return nil
	}
	var retireErr error
	if retire != nil {
		retireErr = retire(profile.key)
	}
	state, err := readAccountProfileState(profile.dir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && state.Backup == "") {
		return retireErr
	}
	if err != nil {
		return errors.Join(retireErr, err)
	}
	rollbackErr := rollbackProfileImport(profile, state.Backup)
	if state.Replacing {
		return errors.Join(retireErr, rollbackErr)
	}
	removeErr := removeProfileArtifact(agentDir, profile.rel)
	return errors.Join(retireErr, rollbackErr, removeErr)
}

// commitAccountProfile completes the artifact half of login after the
// credential row is durable: the rollback copy is removed and the ownership
// marker becomes the clean state future reconciliation reads.
func commitAccountProfile(ctx context.Context, agentDir string, credential ai.Credential) error {
	if err := context.Cause(ctx); err != nil {
		return fmt.Errorf("acp artifact commit: %w", err)
	}
	profile := profileForCredential(agentDir, credential)
	if profile.dir == "" {
		return nil
	}
	state, err := readAccountProfileState(profile.dir)
	if err != nil {
		return err
	}
	harnessID := credentialStringClaim(credential, credentialHarnessKey)
	if harnessID == "" || state.Harness != harnessID || state.AccountKey != profile.key {
		return errors.New("acp: account profile transaction owner mismatch")
	}
	return commitProfileTransaction(agentDir, profile, harnessID, state)
}

func commitProfileTransaction(agentDir string, profile accountProfile, harnessID string, state accountProfileState) error {
	if state.Backup == "" {
		return nil
	}
	if _, ok := rollbackLocation(agentDir, harnessID, state.Backup); !ok {
		return fmt.Errorf("acp: invalid rollback location %q", state.Backup)
	}
	removeErr := removeProfileArtifact(agentDir, state.Backup)
	state.Backup, state.Replacing = "", false
	data, err := json.Marshal(state)
	if err != nil {
		return errors.Join(removeErr, err)
	}
	writeErr := writePrivateFile(filepath.Join(profile.dir, "state.json"), append(data, '\n'))
	if err := errors.Join(removeErr, writeErr); err != nil {
		return fmt.Errorf("acp: commit account profile: %w", err)
	}
	return nil
}

// reconcileAccountProfiles removes complete imported profiles whose account
// row is gone from the authoritative credential view. Profiles without a
// complete state marker are left alone through one commit window: one may be
// mid-import, and an atomic marker write cannot produce a partial marker.
func reconcileAccountProfiles(ctx context.Context, agentDir, harnessID string, credentials []ai.Credential, retire accountProcessRetirer) error {
	valid := map[string]bool{}
	for _, credential := range credentials {
		if credentialStringClaim(credential, credentialHarnessKey) != harnessID {
			continue
		}
		if accountKey := credentialStringClaim(credential, "acpAccountKey"); accountKey != "" {
			valid[accountKey] = true
		}
	}
	base := filepath.Join(profileRoot(agentDir), harnessID)
	entries, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("acp: read account profiles: %w", err)
	}
	var result error
	for _, entry := range entries {
		if err := context.Cause(ctx); err != nil {
			return errors.Join(result, fmt.Errorf("acp artifact reconciliation: %w", err))
		}
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".rollback-") {
			continue
		}
		if err := reconcileProfileDir(agentDir, filepath.Join(base, entry.Name()), filepath.Join(accountRootName, harnessID, entry.Name()), entry, harnessID, valid, retire); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func reconcileProfileDir(agentDir, dir, rel string, entry fs.DirEntry, harnessID string, valid map[string]bool, retire accountProcessRetirer) error {
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return reconcileIncompleteProfile(agentDir, rel, entry)
	}
	if err != nil {
		return fmt.Errorf("acp: read account profile state: %w", err)
	}
	var state accountProfileState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("acp: parse account profile state: %w", err)
	}
	if state.Harness != harnessID || state.AccountKey == "" {
		return nil
	}
	importedAt, validTime := profileImportTime(state.ImportedAt)
	if !validTime {
		return nil
	}
	profile := accountProfile{key: state.AccountKey, rel: rel, dir: dir}
	if state.Backup != "" {
		if valid[state.AccountKey] {
			// The row committed but the process died before discarding rollback state.
			return commitProfileTransaction(agentDir, profile, harnessID, state)
		}
		// A complete profile is written before its credential row is committed.
		// Never let a concurrent broker snapshot treat that commit window as an orphan.
		if time.Since(importedAt) < 2*time.Minute {
			return nil
		}
		rollbackErr := rollbackProfileImport(profile, state.Backup)
		if state.Replacing {
			return rollbackErr
		}
		removeErr := removeProfileArtifact(agentDir, rel)
		return errors.Join(rollbackErr, removeErr)
	}
	if time.Since(importedAt) < 2*time.Minute || valid[state.AccountKey] {
		return nil
	}
	var retireErr error
	if retire != nil {
		retireErr = retire(state.AccountKey)
	}
	var removeErr error
	if err := removeProfileArtifact(agentDir, rel); err != nil {
		removeErr = fmt.Errorf("acp: remove orphaned account profile: %w", err)
	}
	return errors.Join(retireErr, removeErr)
}

func profileImportTime(value string) (time.Time, bool) {
	importedAt, err := time.Parse(time.RFC3339, value)
	return importedAt, err == nil
}

func reconcileIncompleteProfile(agentDir, rel string, entry fs.DirEntry) error {
	// A crash during the first copy can leave a live partial profile with no
	// ownership marker. It is indistinguishable from an import still in
	// progress for one commit window; after that, secrecy wins over keeping
	// an unusable profile for inspection.
	info, err := entry.Info()
	if err != nil {
		return fmt.Errorf("acp: inspect incomplete account profile: %w", err)
	}
	if time.Since(info.ModTime()) < 2*time.Minute {
		return nil
	}
	if err := removeProfileArtifact(agentDir, rel); err != nil {
		return fmt.Errorf("acp: remove incomplete account profile: %w", err)
	}
	return nil
}

// removeProfileArtifact deletes only inside agentDir. Credential metadata and
// broker snapshots are external input, so even a symlink planted below the
// account root must not turn logout or reconciliation into deletion elsewhere.
func removeProfileArtifact(agentDir, rel string) error {
	root, err := os.OpenRoot(agentDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(filepath.FromSlash(rel))
}
