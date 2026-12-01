package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// remoteRefreshSentinel is kept as a local alias for the shared usage contract.
const remoteRefreshSentinel = ai.RemoteRefreshSentinel

// vaultEntry carries an enabled account and its redacted request credential.
type vaultEntry struct {
	Info       ai.CredentialAccountInfo `json:"info"`
	Credential ai.Credential            `json:"credential"`
}

// vaultRequest addresses accounts by their stable provider/identity, not a
// client-local SQLite id. Explicit distinguishes nil identity from selection.
type vaultRequest struct {
	Operation  string                  `json:"operation"`
	Provider   string                  `json:"provider"`
	AccountKey *string                 `json:"accountKey"`
	Explicit   bool                    `json:"explicit"`
	Credential *ai.Credential          `json:"credential,omitempty"`
	Expected   *ai.Credential          `json:"expected,omitempty"`
	Scope      string                  `json:"scope,omitempty"`
	Scopes     []string                `json:"scopes,omitempty"`
	UntilMs    int64                   `json:"untilMs,omitempty"`
	Route      *ai.AccountSessionRoute `json:"route,omitempty"`
	Reserve    bool                    `json:"reserve,omitempty"`
}

// redact returns a credential with its OAuth refresh replaced by a non-secret
// sentinel. Credential is already decoded by the vault, so copying the value
// retains Extra and the provider's exact expiry representation without a
// marshal/unmarshal round trip.
func redact(credential ai.Credential) ai.Credential {
	if credential.Type == ai.CredentialOAuth {
		credential.Refresh = remoteRefreshSentinel
	}
	return credential
}

// entries reads enabled credentials from the canonical vault. API-key config
// references resolve on the broker host; disabled rows and raw refreshes do not
// cross this boundary. The bulk read keeps one snapshot from issuing one SQLite
// query per account, which matters when several TUI requests arrive together.
func (s *Store) entries(ctx context.Context) ([]vaultEntry, error) {
	accounts, err := s.vault.ReadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]vaultEntry, 0, len(accounts))
	for _, account := range accounts {
		result = append(result, vaultEntry{Info: account.Info, Credential: redact(account.Credential)})
	}
	return result, nil
}

// snapshot exposes access credentials to trusted direct clients, never refresh
// material. It is live and uncached, so logout and rotations need no disk cache.
func (s *Store) snapshot(w http.ResponseWriter, r *http.Request) {
	entries, err := s.entries(r.Context())
	if err != nil {
		http.Error(w, "vault read failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(entries)
}

// decodeVaultRequest bounds and validates a single operation without echoing
// credential-bearing bodies or provider errors into HTTP responses or logs.
func decodeVaultRequest(w http.ResponseWriter, r *http.Request) (vaultRequest, bool) {
	var request vaultRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxItemBytes))
	dec.DisallowUnknownFields()
	if dec.Decode(&request) != nil || dec.Decode(new(any)) != io.EOF || request.Provider == "" {
		http.Error(w, "invalid credential request", http.StatusBadRequest)
		return request, false
	}
	return request, true
}

var errVaultConflict = errors.New("credential changed")

// sameRedacted compares the version visible to a client; a concurrent login,
// refresh or logout must not be overwritten by a callback computed on old data.
func sameRedacted(current, expected *ai.Credential) bool {
	if current == nil || expected == nil {
		return current == nil && expected == nil
	}
	safe := redact(*current)
	a, err := json.Marshal(safe)
	if err != nil {
		return false
	}
	b, err := json.Marshal(expected)
	return err == nil && bytes.Equal(a, b)
}

// credential persists account edits and quota blocks on the broker. Generic
// modifications use CAS, never replay a client callback. Metadata-only edits
// may carry the refresh sentinel; it is replaced with the vault's private
// refresh token before the authoritative write.
func (s *Store) credential(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeVaultRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var result any
	var err error
	switch request.Operation {
	case "save", "modify", "import":
		if request.Credential == nil || (request.Credential.Type != ai.CredentialOAuth && request.Credential.Type != ai.CredentialAPIKey) || (request.Operation != "modify" && request.Credential.Refresh == remoteRefreshSentinel) {
			http.Error(w, "invalid credential", http.StatusBadRequest)
			return
		}
		switch request.Operation {
		case "import":
			result, err = s.vault.ImportBrokerAccount(ctx, request.Provider, request.AccountKey, *request.Credential)
		case "save":
			result, err = s.vault.SaveAccount(ctx, request.Provider, request.AccountKey, *request.Credential)
		default:
			modify := func(current *ai.Credential) (*ai.Credential, error) {
				if !sameRedacted(current, request.Expected) {
					return nil, errVaultConflict
				}
				next := *request.Credential
				if next.Refresh == remoteRefreshSentinel {
					if current == nil || current.Type != ai.CredentialOAuth {
						return nil, errors.New("refresh sentinel requires an OAuth account")
					}
					next.Refresh = current.Refresh
				}
				return &next, nil
			}
			var updated *ai.Credential
			if request.Explicit {
				updated, err = s.vault.ModifyAccount(ctx, request.Provider, request.AccountKey, modify)
			} else {
				updated, err = s.vault.Modify(ctx, request.Provider, modify)
			}
			if updated != nil && err == nil {
				safe := redact(*updated)
				result = safe
			}
		}
	case "session-account", "set-session-account":
		if request.Route == nil || request.Route.SessionID == "" || request.Route.ModelID == "" {
			http.Error(w, "invalid session route", http.StatusBadRequest)
			return
		}
		if request.Operation == "session-account" {
			result, err = s.vault.ResolveSessionAccount(ctx, request.Provider, *request.Route, request.Reserve)
		} else {
			err = s.vault.SetSessionAccount(ctx, request.Provider, *request.Route, request.AccountKey)
		}
	case "select":
		if request.AccountKey == nil {
			http.Error(w, "account key required", http.StatusBadRequest)
			return
		}
		result, err = s.vault.SelectAccount(ctx, request.Provider, *request.AccountKey)
	case "delete-account":
		result, err = s.vault.DeleteAccountIdentity(ctx, request.Provider, request.AccountKey)
	case "delete":
		err = s.vault.Delete(ctx, request.Provider)
	case "blocked":
		result, err = s.vault.GetAccountBlockedUntil(ctx, request.Provider, request.AccountKey, request.Scopes)
	case "block":
		err = s.vault.BlockAccount(ctx, request.Provider, request.AccountKey, request.Scope, request.UntilMs)
	case "clear-blocks":
		err = s.vault.ClearAccountBlocks(ctx, request.Provider, request.AccountKey, request.Scopes)
	default:
		http.Error(w, "unknown credential operation", http.StatusBadRequest)
		return
	}
	if errors.Is(err, errVaultConflict) {
		http.Error(w, "credential changed", http.StatusPreconditionFailed)
		return
	}
	if err != nil {
		http.Error(w, "vault operation failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// refresh rechecks the observed version under SQLite's refresh lease. Provider
// exchange and persistence continue even when the waiting HTTP client disconnects.
// A duplicate request reuses the first rotation instead of spending it again.
func (s *Store) refresh(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeVaultRequest(w, r)
	if !ok {
		return
	}
	if !request.Explicit || request.Expected == nil {
		http.Error(w, "explicit account and observed token required", http.StatusBadRequest)
		return
	}
	credential, err := ai.RefreshVaultCredential(r.Context(), s.vault, request.Provider, request.AccountKey, request.Expected)
	if err != nil {
		http.Error(w, "OAuth refresh failed", http.StatusBadGateway)
		return
	}
	var result *ai.Credential
	if credential != nil {
		safe := redact(*credential)
		result = &safe
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// RunRefresher sweeps immediately and every minute, without overlapping sweeps.
// It skips API keys and uses the same leases/version checks as manual refresh.
// Provider failures retain credentials for retry except the provider-specific
// definitive-failure retirement already implemented by the SQLite store.
func (s *Store) RunRefresher(ctx context.Context, report func(error)) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.sweep(ctx); err != nil && ctx.Err() == nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweep refreshes near-expiry accounts sequentially; a failed account must not
// prevent other providers from rotating. No credential details enter errors.
func (s *Store) sweep(ctx context.Context) error {
	accounts, err := s.vault.ListAccounts(ctx)
	if err != nil {
		return errors.New("vault refresher: list failed")
	}
	var failed bool
	for _, account := range accounts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if account.Type != ai.CredentialOAuth {
			continue
		}
		credential, err := s.vault.ReadAccount(ctx, account.ProviderID, account.AccountKey)
		if err != nil {
			failed = true
			continue
		}
		if credential == nil || !credential.HasExpires() || credential.ExpiresMillis() > float64(time.Now().Add(5*time.Minute).UnixMilli()) {
			continue
		}
		// RefreshVaultCredential owns the detached timeout and waits through
		// persistence, so shutdown cannot close SQLite during a rotation.
		_, err = ai.RefreshVaultCredential(ctx, s.vault, account.ProviderID, account.AccountKey, nil)
		if err != nil {
			failed = true
		}
	}
	if failed {
		return errors.New("vault refresher: one or more accounts could not refresh")
	}
	return nil
}
