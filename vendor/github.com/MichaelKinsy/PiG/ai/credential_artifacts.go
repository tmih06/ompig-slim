package ai

import (
	"context"
	"errors"
	"sync"
)

// CredentialArtifactCleaner removes provider-owned local files that accompany
// a stored credential. ACP harness accounts use this for their private profile
// copies; ordinary token credentials have no cleaner.
type CredentialArtifactCleaner func(context.Context, string, Credential) error

// CredentialArtifactReconciler removes provider-owned local artifacts whose
// credential rows are absent from credentials. The input is the authoritative
// enabled credential set for one provider on this client.
type CredentialArtifactReconciler func(context.Context, string, []Credential) error

// ompig-slim addition: CredentialArtifactCommitter finishes a provider-owned artifact transaction
// after its credential row is committed. Login artifact copies use this to
// discard rollback state without exposing credential material.
type CredentialArtifactCommitter func(context.Context, string, Credential) error

// ompig-slim addition: CredentialArtifactRollbacker abandons a provider-owned artifact
// transaction whose credential row was never committed. Unlike cleanup after
// deletion, rollback preserves a pre-existing artifact the failed re-import replaced.
type CredentialArtifactRollbacker func(context.Context, string, Credential) error

var credentialArtifactCleaners sync.Map
var credentialArtifactReconcilers sync.Map
var credentialArtifactCommitters sync.Map
var credentialArtifactRollbackers sync.Map

// RegisterCredentialArtifactCleaner installs a provider's artifact cleaner.
// Registration is idempotent and intended for process startup.
func RegisterCredentialArtifactCleaner(providerID string, cleaner CredentialArtifactCleaner) {
	if providerID == "" || cleaner == nil {
		return
	}
	credentialArtifactCleaners.Store(providerID, cleaner)
}

// RegisterCredentialArtifactReconciler installs a provider's artifact
// reconciler. Registration is idempotent and intended for process startup.
func RegisterCredentialArtifactReconciler(providerID string, reconciler CredentialArtifactReconciler) {
	if providerID == "" || reconciler == nil {
		return
	}
	credentialArtifactReconcilers.Store(providerID, reconciler)
}

// CleanupCredentialArtifacts runs the registered cleaner for providerID. No
// registered cleaner is a valid no-op for credentials that only live in the
// credential store.
func CleanupCredentialArtifacts(ctx context.Context, agentDir, providerID string, credential Credential) error {
	value, ok := credentialArtifactCleaners.Load(providerID)
	if !ok {
		return nil
	}
	cleaner, ok := value.(CredentialArtifactCleaner)
	if !ok {
		return nil
	}
	return cleaner(ctx, agentDir, credential)
}

// RegisterCredentialArtifactCommitter installs a provider's artifact commit
// hook. Registration is idempotent and intended for process startup.
func RegisterCredentialArtifactCommitter(providerID string, committer CredentialArtifactCommitter) {
	if providerID == "" || committer == nil {
		return
	}
	credentialArtifactCommitters.Store(providerID, committer)
}

// CommitCredentialArtifacts runs the registered commit hook for providerID.
// No registered committer is a valid no-op for artifacts that need no
// two-phase credential-row commit.
func CommitCredentialArtifacts(ctx context.Context, agentDir, providerID string, credential Credential) error {
	value, ok := credentialArtifactCommitters.Load(providerID)
	if !ok {
		return nil
	}
	committer, ok := value.(CredentialArtifactCommitter)
	if !ok {
		return nil
	}
	return committer(ctx, agentDir, credential)
}

// RegisterCredentialArtifactRollbacker installs a provider's artifact rollback
// hook. Registration is idempotent and intended for process startup.
func RegisterCredentialArtifactRollbacker(providerID string, rollbacker CredentialArtifactRollbacker) {
	if providerID == "" || rollbacker == nil {
		return
	}
	credentialArtifactRollbackers.Store(providerID, rollbacker)
}

// RollbackCredentialArtifacts runs the registered rollback hook for providerID.
// No registered rollbacker is a valid no-op for artifacts that need no
// two-phase credential-row commit.
func RollbackCredentialArtifacts(ctx context.Context, agentDir, providerID string, credential Credential) error {
	value, ok := credentialArtifactRollbackers.Load(providerID)
	if !ok {
		return nil
	}
	rollbacker, ok := value.(CredentialArtifactRollbacker)
	if !ok {
		return nil
	}
	return rollbacker(ctx, agentDir, credential)
}

// ReconcileCredentialArtifacts runs the registered reconciler for providerID.
// credentials must be the authoritative enabled set for that provider, never a
// partial or failed load.
func ReconcileCredentialArtifacts(ctx context.Context, agentDir, providerID string, credentials []Credential) error {
	value, ok := credentialArtifactReconcilers.Load(providerID)
	if !ok {
		return nil
	}
	reconciler, ok := value.(CredentialArtifactReconciler)
	if !ok {
		return nil
	}
	return reconciler(ctx, agentDir, credentials)
}

// ReconcileRegisteredCredentialArtifacts runs every registered reconciler,
// including providers absent from credentialsByProvider. Absence is meaningful
// in an authoritative snapshot: it is how a provider whose final row was
// deleted on another client receives the empty credential set.
func ReconcileRegisteredCredentialArtifacts(ctx context.Context, agentDir string, credentialsByProvider map[string][]Credential) error {
	var result error
	credentialArtifactReconcilers.Range(func(providerValue, reconcilerValue any) bool {
		providerID, providerOK := providerValue.(string)
		reconciler, reconcilerOK := reconcilerValue.(CredentialArtifactReconciler)
		if !providerOK || !reconcilerOK {
			return true
		}
		result = errors.Join(result, reconciler(ctx, agentDir, credentialsByProvider[providerID]))
		return context.Cause(ctx) == nil
	})
	return result
}
