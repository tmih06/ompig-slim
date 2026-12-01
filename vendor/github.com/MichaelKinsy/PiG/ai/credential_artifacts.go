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

var credentialArtifactCleaners sync.Map
var credentialArtifactReconcilers sync.Map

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
