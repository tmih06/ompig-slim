package acp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"ompig-slim/internal/privatefs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// Harness account profiles are harness-native config directories copied into
// the agent dir. The SQLite credential carries only identity and the profile
// location; token values stay in the harness's own file format and are never
// used by ompig-slim for a direct model request.
const (
	accountRootName       = "acp-accounts"
	accountKeyEnv         = "OMPIG_ACP_ACCOUNT_KEY"
	accountDirEnv         = "OMPIG_ACP_ACCOUNT_DIR"
	accountSigEnv         = "OMPIG_ACP_ACCOUNT_SIG"
	credentialProfileKey  = "acpProfile"
	credentialHarnessKey  = "acpHarness"
	credentialImportedKey = "acpImportedAt"
	maxProfileFileBytes   = 4 << 20
)

type accountProfile struct {
	key string
	rel string
	dir string
}

// profileRoot holds the account-isolated harness configuration directories.
func profileRoot(agentDir string) string {
	return filepath.Join(agentDir, accountRootName)
}

func accountKeyDigest(accountKey string) string {
	sum := sha256.Sum256([]byte(accountKey))
	return hex.EncodeToString(sum[:])[:24]
}

func profileForAccount(root, harnessID, accountKey string) accountProfile {
	rel := filepath.Join(accountRootName, harnessID, accountKeyDigest(accountKey))
	return accountProfile{key: accountKey, rel: rel, dir: filepath.Join(filepath.Dir(root), rel)}
}

// profileForCredential reads the profile recorded at login. The path is
// relative to the agent directory so moving a profile does not orphan it.
func profileForCredential(agentDir string, credential ai.Credential) accountProfile {
	rel := credentialStringClaim(credential, credentialProfileKey)
	if rel == "" {
		return accountProfile{}
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	root := filepath.Clean(profileRoot(agentDir))
	dir := filepath.Clean(filepath.Join(agentDir, clean))
	inside, err := filepath.Rel(root, dir)
	if err != nil || inside == "." || inside == ".." || strings.HasPrefix(inside, ".."+string(os.PathSeparator)) || filepath.IsAbs(inside) {
		return accountProfile{}
	}
	parts := strings.Split(inside, string(os.PathSeparator))
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return accountProfile{}
	}
	if harnessID := credentialStringClaim(credential, credentialHarnessKey); harnessID != "" && parts[0] != harnessID {
		return accountProfile{}
	}
	key := credentialStringClaim(credential, "acpAccountKey")
	if key != "" && parts[1] != accountKeyDigest(key) {
		return accountProfile{}
	}
	return accountProfile{key: key, rel: rel, dir: dir}
}

func credentialStringClaim(credential ai.Credential, key string) string {
	raw, ok := credential.Extra[key]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func jsonClaim(value string) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		// encoding/json cannot fail for a string; the null branch only satisfies
		// the error contract and is unreachable in practice.
		return json.RawMessage("null")
	}
	return data
}

func supportsAccountImport(harnessID string) bool {
	return harnessID == harnessClaude || harnessID == harnessAgy
}

// login imports the account the harness CLI is currently signed in with. The
// user switches accounts in the harness's own UI and repeats /login for each
// one; the harness remains the owner of authentication and token refresh.
func (b *bridge) login(ctx context.Context, interaction ai.AuthInteraction, _ ai.LoginOptions) (ai.Credential, error) {
	if !supportsAccountImport(b.spec.id) {
		return ai.Credential{}, fmt.Errorf("%s accounts cannot be imported yet; sign in with the %s CLI", b.spec.name, b.spec.name)
	}
	if interaction.Notify != nil {
		interaction.Notify(ai.AuthProgressEvent{Message: "Reading the current " + b.spec.name + " sign-in"})
	}
	agentDir := filepath.Dir(b.cache.path)
	credential, err := importCurrentAccount(ctx, b.spec, profileRoot(agentDir), b.retireAccount)
	if err != nil {
		return ai.Credential{}, err
	}
	label := credentialStringClaim(credential, "email")
	if label == "" {
		label = credential.AccountID
	}
	if interaction.Notify != nil && label != "" {
		interaction.Notify(ai.AuthInfoEvent{Message: "Imported " + b.spec.name + " account " + label})
	}
	return credential, nil
}

// accountInstallHook runs after the account key is known and before its
// profile files are replaced. Login uses it to retire the harness processes
// that could otherwise write their in-memory old token back over the import.
type accountInstallHook func(accountKey string) error

func importCurrentAccount(ctx context.Context, spec harness, root string, hooks ...accountInstallHook) (ai.Credential, error) {
	if err := context.Cause(ctx); err != nil {
		return ai.Credential{}, fmt.Errorf("acp import: %w", err)
	}
	var hook accountInstallHook
	if len(hooks) != 0 {
		hook = hooks[0]
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ai.Credential{}, fmt.Errorf("acp: home directory: %w", err)
	}
	switch spec.id {
	case harnessClaude:
		return importClaudeAccount(home, root, hook)
	case harnessAgy:
		return importAgyAccount(home, root, hook)
	}
	return ai.Credential{}, fmt.Errorf("acp: %s does not support account import", spec.name)
}

type profileCopy struct {
	src      string
	rel      string
	required bool
}

type claudeCredentialsFile struct {
	ClaudeOAuth struct {
		AccessToken      string `json:"accessToken"`
		RefreshToken     string `json:"refreshToken"`
		AccountUUID      string `json:"accountUuid"`
		OrganizationUUID string `json:"organizationUuid"`
		SubscriptionType string `json:"subscriptionType"`
	} `json:"claudeAiOauth"`
}

type claudeStateFile struct {
	OAuthAccount struct {
		EmailAddress     string `json:"emailAddress"`
		AccountUUID      string `json:"accountUuid"`
		OrganizationUUID string `json:"organizationUuid"`
		OrganizationName string `json:"organizationName"`
	} `json:"oauthAccount"`
}

func importClaudeAccount(home, root string, hook accountInstallHook) (ai.Credential, error) {
	configDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if configDir == "" {
		configDir = filepath.Join(home, ".claude")
	}
	credentialsDir := configDir
	if secureDir, overridden := os.LookupEnv("CLAUDE_SECURESTORAGE_CONFIG_DIR"); overridden {
		credentialsDir = filepath.Join(home, ".claude")
		if strings.TrimSpace(secureDir) != "" {
			credentialsDir = secureDir
		}
	}
	credentialsPath := filepath.Join(credentialsDir, ".credentials.json")
	data, err := readProfileFile(credentialsPath)
	if err != nil {
		return ai.Credential{}, fmt.Errorf("claude code file-backed sign-in not found at %s. On macOS, or when secure storage is enabled, sign in with CLAUDE_CONFIG_DIR pointed at a file-backed account and run /login again: %w", credentialsPath, err)
	}
	var stored claudeCredentialsFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return ai.Credential{}, fmt.Errorf("claude code credentials at %s are not valid JSON: %w", credentialsPath, err)
	}
	grant := stored.ClaudeOAuth
	if grant.AccessToken == "" && grant.RefreshToken == "" {
		return ai.Credential{}, errors.New("claude code credentials contain no OAuth token; sign in with the claude CLI first")
	}

	// Without CLAUDE_CONFIG_DIR the account state is ~/.claude.json, beside
	// the config directory. Once a directory is explicit it lives inside it.
	statePath := filepath.Join(configDir, ".claude.json")
	if _, err := statProfileFile(statePath); errors.Is(err, fs.ErrNotExist) && filepath.Clean(configDir) == filepath.Clean(filepath.Join(home, ".claude")) {
		statePath = filepath.Join(home, ".claude.json")
	}
	var state claudeStateFile
	if stateData, err := readProfileFile(statePath); err == nil {
		// The state file only adds display metadata. Claude can still be
		// imported from its credential UUID when user project state is malformed.
		if err := json.Unmarshal(stateData, &state); err != nil {
			state = claudeStateFile{}
		}
	}

	email := state.OAuthAccount.EmailAddress
	accountID := firstNonEmpty(grant.AccountUUID, state.OAuthAccount.AccountUUID)
	orgID := firstNonEmpty(grant.OrganizationUUID, state.OAuthAccount.OrganizationUUID)
	if accountID == "" && email == "" {
		accountID = "refresh:" + shortSecretHash(grant.RefreshToken+grant.AccessToken)
	}
	accountKey := acpAccountKey(accountID, email, "", orgID)
	profile := profileForAccount(root, harnessClaude, accountKey)
	copies := []profileCopy{
		{src: credentialsPath, rel: ".credentials.json", required: true},
		{src: statePath, rel: ".claude.json"},
		{src: filepath.Join(configDir, "settings.json"), rel: "settings.json"},
		{src: filepath.Join(configDir, "CLAUDE.md"), rel: "CLAUDE.md"},
	}
	credential, err := installAccountImport(harnessClaude, profile, copies, accountIdentity{
		accountID: accountID,
		email:     email,
		orgID:     orgID,
		orgName:   state.OAuthAccount.OrganizationName,
		plan:      grant.SubscriptionType,
	}, hook)
	if err != nil {
		return ai.Credential{}, fmt.Errorf("copy Claude Code account profile: %w", err)
	}
	return credential, nil
}

type agyTokenFile struct {
	AuthMethod string `json:"auth_method"`
	Token      struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Expiry       string `json:"expiry"`
	} `json:"token"`
	IDToken      string `json:"id_token"`
	IDTokenEmail string `json:"id_token_email"`
	ProjectID    string `json:"project_id"`
	Region       string `json:"region"`
}

func importAgyAccount(home, root string, hook accountInstallHook) (ai.Credential, error) {
	geminiDir := firstNonEmpty(os.Getenv("OMPIG_ACP_AGY_DIR"), os.Getenv("GEMINI_CONFIG_DIR"))
	if geminiDir == "" {
		geminiDir = filepath.Join(home, ".gemini")
	}
	appDir := filepath.Join(geminiDir, "antigravity-cli")
	tokenPath := filepath.Join(appDir, "antigravity-oauth-token")
	data, err := readProfileFile(tokenPath)
	if err != nil {
		return ai.Credential{}, fmt.Errorf("antigravity file-backed sign-in not found at %s. Sign in with the agy CLI using AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 (or set OMPIG_ACP_AGY_DIR to the profile's gemini directory) and run /login again: %w", tokenPath, err)
	}
	var stored agyTokenFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return ai.Credential{}, fmt.Errorf("antigravity credentials at %s are not valid JSON: %w", tokenPath, err)
	}
	if stored.AuthMethod != "" && stored.AuthMethod != "consumer" {
		return ai.Credential{}, fmt.Errorf("antigravity auth method %q is not a consumer Google sign-in", stored.AuthMethod)
	}
	if stored.Token.AccessToken == "" || stored.Token.RefreshToken == "" {
		return ai.Credential{}, errors.New("antigravity credentials contain no consumer OAuth token; sign in with the agy CLI first")
	}
	email, subject := agyIdentity(stored)
	accountID := subject
	if accountID == "" && email == "" {
		accountID = "refresh:" + shortSecretHash(stored.Token.RefreshToken)
	}
	if stored.ProjectID != "" && accountID != "" {
		// Google Cloud projects can hold separate quotas for the same user.
		accountID += "|project:" + stored.ProjectID
	}
	accountKey := acpAccountKey(accountID, email, stored.ProjectID, "")
	profile := profileForAccount(root, harnessAgy, accountKey)
	copies := []profileCopy{
		{src: tokenPath, rel: filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"), required: true},
		{src: filepath.Join(appDir, "settings.json"), rel: filepath.Join(".gemini", "antigravity-cli", "settings.json")},
		{src: filepath.Join(appDir, "installation_id"), rel: filepath.Join(".gemini", "antigravity-cli", "installation_id")},
		{src: filepath.Join(appDir, "cache", "default_project_id.txt"), rel: filepath.Join(".gemini", "antigravity-cli", "cache", "default_project_id.txt")},
		{src: filepath.Join(appDir, "cache", "onboarding.json"), rel: filepath.Join(".gemini", "antigravity-cli", "cache", "onboarding.json")},
	}
	credential, err := installAccountImport(harnessAgy, profile, copies, accountIdentity{
		accountID: accountID,
		projectID: stored.ProjectID,
		email:     email,
		region:    stored.Region,
		extra: map[string]string{
			"authMethod": firstNonEmpty(stored.AuthMethod, "consumer"),
		},
	}, hook)
	if err != nil {
		return ai.Credential{}, fmt.Errorf("copy Antigravity account profile: %w", err)
	}
	return credential, nil
}

func agyIdentity(stored agyTokenFile) (email, subject string) {
	email = stored.IDTokenEmail
	if stored.IDToken == "" {
		return email, ""
	}
	parts := strings.Split(stored.IDToken, ".")
	if len(parts) < 2 {
		return email, ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return email, ""
	}
	var claims struct {
		Email   string `json:"email"`
		Subject string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return email, ""
	}
	return firstNonEmpty(claims.Email, email), claims.Subject
}

type accountIdentity struct {
	accountID string
	projectID string
	email     string
	orgID     string
	orgName   string
	plan      string
	region    string
	extra     map[string]string
}

type accountProfileState struct {
	Harness    string `json:"harness"`
	AccountKey string `json:"accountKey"`
	ImportedAt string `json:"importedAt"`
	// Backup and Replacing exist only while the credential-row commit is
	// unresolved. They let a failed re-import restore the profile it replaced.
	Backup    string `json:"backup,omitempty"`
	Replacing bool   `json:"replacing,omitempty"`
}

type profileRollbackManifest struct {
	Files []profileRollbackFile `json:"files"`
}

type profileRollbackFile struct {
	Rel     string `json:"rel"`
	Present bool   `json:"present"`
}

// installAccountImport writes the profile's known files atomically behind a
// transaction marker, then turns that marker into clean ownership state when
// the credential row commits. A failed re-import never removes the previously
// working profile: every file replacement is atomic, and the marker is the
// only ownership proof reconciliation trusts.
func installAccountImport(harnessID string, profile accountProfile, copies []profileCopy, identity accountIdentity, hook accountInstallHook) (ai.Credential, error) {
	if hook != nil {
		if err := hook(profile.key); err != nil {
			return ai.Credential{}, fmt.Errorf("retire existing harness account processes: %w", err)
		}
	}
	statePath := filepath.Join(profile.dir, "state.json")
	_, statErr := os.Stat(statePath)
	replacing := statErr == nil
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return ai.Credential{}, fmt.Errorf("inspect existing account profile: %w", statErr)
	}
	backupRel, err := prepareProfileRollback(profile, copies)
	if err != nil {
		return ai.Credential{}, fmt.Errorf("prepare account profile rollback: %w", err)
	}
	importedAt := time.Now().UTC().Format(time.RFC3339)
	state, err := json.Marshal(accountProfileState{Harness: harnessID, AccountKey: profile.key, ImportedAt: importedAt, Backup: backupRel, Replacing: replacing})
	if err != nil {
		return ai.Credential{}, err
	}
	if err := copyAccountProfile(profile.dir, copies, append(state, '\n')); err != nil {
		rollbackErr := rollbackProfileImport(profile, backupRel)
		if !replacing {
			rollbackErr = errors.Join(rollbackErr, removeProfileArtifact(profileAgentDir(profile), profile.rel))
		}
		return ai.Credential{}, errors.Join(err, rollbackErr)
	}
	return newAccountCredential(harnessID, profile, identity, importedAt), nil
}

func profileAgentDir(profile accountProfile) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(profile.dir)))
}

// prepareProfileRollback snapshots exactly the files an import is about to
// replace. The backup stays inside the private account root and is removed by
// the artifact commit hook once the credential row exists.
func prepareProfileRollback(profile accountProfile, copies []profileCopy) (string, error) {
	agentDir := profileAgentDir(profile)
	harnessDir := filepath.Dir(profile.dir)
	backupName := fmt.Sprintf(".rollback-%s-%d", filepath.Base(profile.dir), time.Now().UnixNano())
	backupDir := filepath.Join(harnessDir, backupName)
	backupRel, err := filepath.Rel(agentDir, backupDir)
	if err != nil {
		return "", err
	}
	entries := append([]profileCopy(nil), copies...)
	entries = append(entries, profileCopy{rel: "state.json"})
	manifest := profileRollbackManifest{Files: make([]profileRollbackFile, 0, len(entries))}
	created := false
	discard := func(cause error) (string, error) {
		if created {
			cause = errors.Join(cause, removeProfileArtifact(agentDir, backupRel))
		}
		return "", cause
	}
	for _, entry := range entries {
		dest := filepath.Join(profile.dir, entry.rel)
		data, readErr := readProfileFile(dest)
		present := readErr == nil
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			return discard(readErr)
		}
		if present {
			if err := writePrivateFile(filepath.Join(backupDir, entry.rel), data); err != nil {
				return discard(err)
			}
			created = true
		}
		manifest.Files = append(manifest.Files, profileRollbackFile{Rel: filepath.ToSlash(entry.rel), Present: present})
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return discard(err)
	}
	if err := writePrivateFile(filepath.Join(backupDir, "manifest.json"), append(data, '\n')); err != nil {
		return discard(err)
	}
	return filepath.ToSlash(backupRel), nil
}

func rollbackLocation(agentDir, harnessID, rel string) (string, bool) {
	if rel == "" {
		return "", false
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	parts := strings.Split(clean, string(os.PathSeparator))
	if len(parts) != 3 || parts[0] != accountRootName || parts[1] != harnessID || !strings.HasPrefix(parts[2], ".rollback-") {
		return "", false
	}
	dir := filepath.Join(agentDir, clean)
	root := filepath.Clean(filepath.Join(profileRoot(agentDir), harnessID))
	inside, err := filepath.Rel(root, dir)
	if err != nil || inside == "." || inside == ".." || strings.HasPrefix(inside, ".."+string(os.PathSeparator)) || filepath.IsAbs(inside) {
		return "", false
	}
	return dir, true
}

// rollbackProfileImport restores every replaced file from the transaction
// backup and removes files the failed import added. The backup is removed only
// after a complete restore. It deliberately leaves unknown runtime files alone.
func rollbackProfileImport(profile accountProfile, backupRel string) error {
	agentDir := profileAgentDir(profile)
	harnessID := filepath.Base(filepath.Dir(profile.dir))
	backupDir, ok := rollbackLocation(agentDir, harnessID, backupRel)
	if !ok {
		return fmt.Errorf("invalid rollback location %q", backupRel)
	}
	data, err := readProfileFile(filepath.Join(backupDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("read rollback manifest: %w", err)
	}
	var manifest profileRollbackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("parse rollback manifest: %w", err)
	}
	restore := func(entry profileRollbackFile) error {
		rel := filepath.Clean(filepath.FromSlash(entry.Rel))
		if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || strings.Contains(rel, string(os.PathSeparator)+".."+string(os.PathSeparator)) {
			return fmt.Errorf("invalid rollback file %q", entry.Rel)
		}
		dest := filepath.Join(profile.dir, rel)
		if !entry.Present {
			if err := os.Remove(dest); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		data, err := readProfileFile(filepath.Join(backupDir, rel))
		if err != nil {
			return err
		}
		return writePrivateFile(dest, data)
	}
	var result error
	var stateEntry *profileRollbackFile
	for i := range manifest.Files {
		entry := &manifest.Files[i]
		if filepath.Clean(filepath.FromSlash(entry.Rel)) == "state.json" {
			stateEntry = entry
			continue
		}
		if err := restore(*entry); err != nil {
			result = errors.Join(result, err)
		}
	}
	// Leave the failed import's transaction marker in place unless every file it
	// replaced was restored; reconciliation can then finish the rollback instead
	// of the backup becoming an untracked leftover.
	if result == nil && stateEntry != nil {
		result = restore(*stateEntry)
	}
	if result != nil {
		// Keep the backup when any restore fails: it may be the only remaining
		// copy of the pre-import credential files.
		return result
	}
	return removeProfileArtifact(agentDir, backupRel)
}

func newAccountCredential(harnessID string, profile accountProfile, identity accountIdentity, importedAt string) ai.Credential {
	extra := map[string]json.RawMessage{
		credentialHarnessKey:  jsonClaim(harnessID),
		credentialProfileKey:  jsonClaim(filepath.ToSlash(profile.rel)),
		credentialImportedKey: jsonClaim(importedAt),
		"acpAccountKey":       jsonClaim(profile.key),
	}
	for key, value := range map[string]string{
		"email":    identity.email,
		"orgId":    identity.orgID,
		"orgName":  identity.orgName,
		"planType": identity.plan,
		"region":   identity.region,
	} {
		if value != "" {
			extra[key] = jsonClaim(value)
		}
	}
	for key, value := range identity.extra {
		if value != "" {
			extra[key] = jsonClaim(value)
		}
	}
	credential := ai.Credential{
		Type:      ai.CredentialOAuth,
		AccountID: identity.accountID,
		ProjectID: identity.projectID,
		Extra:     extra,
	}
	// The harness owns token freshness inside the copied profile. An absent
	// expiry is explicit so the core never invokes a meaningless refresh.
	credential.ClearExpires()
	return credential
}

func acpAccountKey(accountID, email, projectID, orgID string) string {
	base := firstNonEmpty(accountID, email, projectID)
	if orgID != "" {
		return base + "|org:" + orgID
	}
	return base
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func shortSecretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])[:16]
}

func statProfileFile(path string) (os.FileInfo, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(filepath.Base(path))
}

func readProfileFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Base(path)
	info, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if info.Size() > maxProfileFileBytes {
		return nil, fmt.Errorf("file is larger than %d bytes", maxProfileFileBytes)
	}
	return root.ReadFile(name)
}

// copyAccountProfile replaces only the known files of an account profile.
// Harness runtime state that unknown files represent is deliberately left in
// place; a re-import refreshes credentials and selected settings, it does not
// wipe the isolated profile's sessions. Individual writes are atomic, so a
// crash can leave a mixed copy but never a truncated file; the pre-copy
// transaction marker is what makes that mixed copy recoverable.
func copyAccountProfile(dir string, copies []profileCopy, state []byte) error {
	// MkdirAll's mode applies only to directories it creates; an existing
	// parent keeps its permissions. Restrict every account-root level so a
	// pre-existing loose directory cannot expose the token files below it.
	harnessDir := filepath.Dir(dir)
	root := filepath.Dir(harnessDir)
	if filepath.Base(root) == accountRootName {
		if err := privatefs.EnsurePrivateDir(root); err != nil {
			return err
		}
		if err := privatefs.EnsurePrivateDir(harnessDir); err != nil {
			return err
		}
	}
	if err := privatefs.EnsurePrivateDir(dir); err != nil {
		return err
	}
	// Open the transaction before any credential file changes. A crash during
	// the copy then still leaves the marker reconciliation needs to roll back.
	if err := writePrivateFile(filepath.Join(dir, "state.json"), state); err != nil {
		return err
	}
	for _, entry := range copies {
		data, err := readProfileFile(entry.src)
		if err != nil {
			if entry.required {
				return err
			}
			// An absent or unreadable optional source must not leave the
			// previous import's file behind as account state.
			dest := filepath.Join(dir, entry.rel)
			if removeErr := os.Remove(dest); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				return removeErr
			}
			continue
		}
		if err := writePrivateFile(filepath.Join(dir, entry.rel), data); err != nil {
			return err
		}
	}
	return nil
}

func writePrivateFile(path string, data []byte) error {
	if err := privatefs.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	return privatefs.WriteFileAtomic(path, data, 0o600, nil)
}

// credentialEnv is the provider-auth hook that scopes one request to an
// imported account. Token values are not in the credential row; the profile
// directory is the harness-native credential bundle.
func (b *bridge) credentialEnv(credential ai.Credential) map[string]string {
	agentDir := filepath.Dir(b.cache.path)
	profile := profileForCredential(agentDir, credential)
	if profile.dir == "" {
		return nil
	}
	env := map[string]string{
		accountKeyEnv: profile.key,
		accountDirEnv: profile.dir,
	}
	env[accountSigEnv] = b.signAccount(profile.key, profile.dir)
	return env
}

func (b *bridge) signAccount(key, dir string) string {
	mac := hmac.New(sha256.New, []byte(b.accountSecret))
	material := make([]byte, 0, len(key)+len(dir)+1)
	material = append(material, key...)
	material = append(material, 0)
	material = append(material, dir...)
	if _, err := mac.Write(material); err != nil {
		// hash.Hash writes cannot fail; the empty signature only keeps the error
		// contract explicit for an unreachable implementation violation.
		return ""
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// validateCredentialProfile reports a missing imported harness profile before
// a request starts. A row synchronized to another machine has the metadata but
// not the machine-local profile files, so it must be imported there.
func (b *bridge) validateCredentialProfile(credential ai.Credential) error {
	agentDir := filepath.Dir(b.cache.path)
	profile := profileForCredential(agentDir, credential)
	if profile.dir == "" {
		return fmt.Errorf("%s account authentication required: profile is missing; run /login %s to import it on this machine", b.spec.name, b.providerID())
	}
	required := filepath.Join(profile.dir, ".credentials.json")
	if b.spec.id == harnessAgy {
		required = filepath.Join(profile.dir, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	}
	if _, err := os.Stat(required); err != nil {
		return fmt.Errorf("%s account authentication required: profile is incomplete at %s; run /login %s again on this machine", b.spec.name, profile.dir, b.providerID())
	}
	return nil
}

// accountFromEnv extracts the internal account routing values auth resolution
// added to a request. The values cross the generic provider-env map, so they
// are authenticated with the bridge's process-local key: request env can never
// mint or silently replace a routed account. A partial or forged handoff is an
// error rather than an ambient-account fallback.
func (b *bridge) accountFromEnv(values map[string]string) (accountProfile, error) {
	if values == nil {
		return accountProfile{}, nil
	}
	key, hasKey := values[accountKeyEnv]
	dir, hasDir := values[accountDirEnv]
	sig, hasSig := values[accountSigEnv]
	if !hasKey && !hasDir && !hasSig {
		return accountProfile{}, nil
	}
	if !hasKey || !hasDir || !hasSig || key == "" || dir == "" || sig == "" {
		return accountProfile{}, errors.New("acp: incomplete internal account routing values")
	}
	if !hmac.Equal([]byte(b.signAccount(key, dir)), []byte(sig)) {
		return accountProfile{}, errors.New("acp: invalid internal account routing values")
	}
	return accountProfile{key: key, dir: dir}, nil
}

// launchForAccount applies the isolated profile to the harness ACP process.
// The internal routing keys are never passed to the harness itself.
func (l launch) forAccount(spec harness, account accountProfile) launch {
	out := launch{path: l.path, args: append([]string(nil), l.args...), env: append([]string(nil), l.env...), cli: l.cli}
	if account.dir == "" {
		return out
	}
	switch spec.id {
	case harnessClaude:
		// CLAUDE_CONFIG_DIR isolates settings and state, while the separate
		// secure-storage variable wins credential-store selection on current
		// Claude builds. Both must be pinned: a user-wide secure-storage value
		// would otherwise let the process escape its routed account.
		out.env = mergeEnv(out.env, "CLAUDE_CONFIG_DIR", account.dir)
		out.env = mergeEnv(out.env, "CLAUDE_SECURESTORAGE_CONFIG_DIR", account.dir)
	case harnessAgy:
		out.args = append(out.args, "--gemini-dir", agyGeminiDir(account.dir), "--app-data-dir", "antigravity-cli")
		out.env = agyFileAuthEnv(out.env)
	}
	return out
}

// forQuota applies an account to a one-shot quota command. agy's print mode
// has no --gemini-dir flag, so the probe gets a synthetic HOME. That is safe
// here because the one-shot command never runs user shell commands; the ACP
// server itself keeps the user's HOME and uses flags instead.
func (l launch) forQuota(spec harness, account accountProfile) launch {
	out := l.forAccount(spec, account)
	if account.dir == "" {
		return out
	}
	if spec.id == harnessAgy {
		out.args = l.args
		out.env = mergeEnv(out.env, "HOME", account.dir)
	}
	return out
}

func agyGeminiDir(profileDir string) string {
	return filepath.Join(profileDir, ".gemini")
}

func agyFileAuthEnv(env []string) []string {
	// agy's keyring is global to the machine, so multi-account profiles must
	// use its file token store. The exact escape hatch changed across CLI
	// versions: 1.5.16 honors AGY_CLI_FORCE_FILE_TOKEN_STORAGE, 1.4.x honors
	// AGY_ACP_FORCE_FILE_STORAGE, and the sshDetector every version shares
	// treats a nonempty SSH_TTY as a file-only headless session. The legacy
	// SSH_CONNECTION marker is kept for builds that probe it instead.
	env = mergeEnv(env, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "1")
	env = mergeEnv(env, "AGY_ACP_FORCE_FILE_STORAGE", "1")
	env = mergeEnv(env, "SSH_TTY", "omp-agy-file-auth")
	env = mergeEnv(env, "SSH_CONNECTION", "127.0.0.1 0 127.0.0.1 0")
	return mergeEnv(env, "AGY_CLI_DISABLE_AUTO_UPDATE", "1")
}

func mergeEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}
