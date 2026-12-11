package acp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

func writeFixtureFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fixtureHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestImportClaudeAccountCopiesProfileWithoutStoringTokens(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"fixture-access-token","refreshToken":"fixture-refresh-token","accountUuid":"account-1","organizationUuid":"org-1","subscriptionType":"pro"}}`)
	writeFixtureFile(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"emailAddress":"user@example.test","accountUuid":"account-1","organizationUuid":"org-1","organizationName":"Fixture Org"}}`)
	writeFixtureFile(t, filepath.Join(home, ".claude", "settings.json"), `{"model":"opus"}`)
	agentDir := t.TempDir()

	credential, err := importCurrentAccount(t.Context(), harness{id: harnessClaude, name: "Claude Code"}, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	if credential.Type != ai.CredentialOAuth || credential.Access != "" || credential.Refresh != "" || credential.HasExpires() {
		t.Fatalf("credential carries harness token material: %+v", credential)
	}
	if credential.AccountID != "account-1" || credentialStringClaim(credential, "email") != "user@example.test" || credentialStringClaim(credential, "orgId") != "org-1" {
		t.Fatalf("identity = %+v", credential)
	}
	profile := profileForCredential(agentDir, credential)
	if profile.key != "account-1|org:org-1" || !strings.HasPrefix(profile.dir, filepath.Join(agentDir, accountRootName)+string(os.PathSeparator)) {
		t.Fatalf("profile = %+v", profile)
	}
	for _, name := range []string{".credentials.json", ".claude.json", "settings.json"} {
		if _, err := os.Stat(filepath.Join(profile.dir, name)); err != nil {
			t.Fatalf("copied %s: %v", name, err)
		}
	}
	encoded, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"fixture-access-token", "fixture-refresh-token"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("credential row contains %s: %s", secret, encoded)
		}
	}
	copied, err := os.ReadFile(filepath.Join(profile.dir, ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(copied), "fixture-refresh-token") {
		t.Fatal("harness-native credential file was not copied")
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{
			profile.dir: 0o700,
			filepath.Join(profile.dir, ".credentials.json"): 0o600,
			filepath.Join(profile.dir, "state.json"):        0o600,
		} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Fatalf("%s mode = %o, want %o", path, got, want)
			}
		}
	}
}

func TestImportAgyAccountCopiesNestedProfileWithoutStoringTokens(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("GEMINI_CONFIG_DIR", "")
	claims, err := json.Marshal(map[string]string{"email": "agy@example.test", "sub": "subject-1"})
	if err != nil {
		t.Fatal(err)
	}
	idToken := "header." + base64.RawURLEncoding.EncodeToString(claims) + ".signature"
	appDir := filepath.Join(home, ".gemini", "antigravity-cli")
	writeFixtureFile(t, filepath.Join(appDir, "antigravity-oauth-token"), `{"auth_method":"consumer","token":{"access_token":"fixture-agy-access","refresh_token":"fixture-agy-refresh","expiry":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"},"id_token":"`+idToken+`","project_id":"project-1","region":"us"}`)
	writeFixtureFile(t, filepath.Join(appDir, "settings.json"), `{"theme":"fixture"}`)
	writeFixtureFile(t, filepath.Join(appDir, "installation_id"), "installation-1")
	writeFixtureFile(t, filepath.Join(appDir, "cache", "default_project_id.txt"), "project-1")
	agentDir := t.TempDir()

	credential, err := importCurrentAccount(t.Context(), harness{id: harnessAgy, name: "Antigravity"}, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	if credential.Access != "" || credential.Refresh != "" || credential.HasExpires() {
		t.Fatalf("credential carries harness token material: %+v", credential)
	}
	if credentialStringClaim(credential, "email") != "agy@example.test" || credential.ProjectID != "project-1" || !strings.Contains(credential.AccountID, "subject-1") {
		t.Fatalf("identity = %+v", credential)
	}
	profile := profileForCredential(agentDir, credential)
	for _, name := range []string{".gemini/antigravity-cli/antigravity-oauth-token", ".gemini/antigravity-cli/settings.json", ".gemini/antigravity-cli/installation_id", ".gemini/antigravity-cli/cache/default_project_id.txt"} {
		if _, err := os.Stat(filepath.Join(profile.dir, filepath.FromSlash(name))); err != nil {
			t.Fatalf("copied %s: %v", name, err)
		}
	}
	encoded, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"fixture-agy-access", "fixture-agy-refresh", idToken} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("credential row contains secret material: %s", encoded)
		}
	}
}

func TestImportClaudeAccountReadsSecureStorageOverride(t *testing.T) {
	home := fixtureHome(t)
	secureDir := filepath.Join(home, "secure-account")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "config-without-credential"))
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", secureDir)
	writeFixtureFile(t, filepath.Join(secureDir, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"fixture-access-token","refreshToken":"fixture-refresh-token","accountUuid":"secure-account-1"}}`)
	agentDir := t.TempDir()
	credential, err := importCurrentAccount(t.Context(), harness{id: harnessClaude, name: "Claude Code"}, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	if credential.AccountID != "secure-account-1" {
		t.Fatalf("identity = %+v", credential)
	}
}

func TestReimportRemovesStaleOptionalProfileFiles(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"fixture-access-token","refreshToken":"fixture-refresh-token","accountUuid":"account-1"}}`)
	writeFixtureFile(t, filepath.Join(home, ".claude", "settings.json"), `{}`)
	agentDir := t.TempDir()
	spec := harness{id: harnessClaude, name: "Claude Code"}
	credential, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, credential)
	runtimeState := filepath.Join(profile.dir, "projects", "session.jsonl")
	writeFixtureFile(t, runtimeState, `{"turn":1}`+"\n")
	if err := os.Remove(filepath.Join(home, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"replacement-access-token","refreshToken":"replacement-refresh-token","accountUuid":"account-1"}}`)
	hookCalled := false
	hook := func(accountKey string) error {
		hookCalled = true
		if accountKey != profile.key {
			t.Errorf("hook account key = %q, want %q", accountKey, profile.key)
		}
		copied, readErr := os.ReadFile(filepath.Join(profile.dir, ".credentials.json"))
		if readErr != nil || !strings.Contains(string(copied), "fixture-refresh-token") {
			t.Errorf("install hook ran after the profile was replaced: %q, %v", copied, readErr)
		}
		return nil
	}
	if _, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir), hook); err != nil {
		t.Fatal(err)
	}
	if !hookCalled {
		t.Fatal("install hook did not run before replacing the profile")
	}
	copied, err := os.ReadFile(filepath.Join(profile.dir, ".credentials.json"))
	if err != nil || !strings.Contains(string(copied), "replacement-refresh-token") {
		t.Fatalf("re-imported credential = %q, %v", copied, err)
	}
	if _, err := os.Stat(filepath.Join(profile.dir, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("stale settings remained: %v", err)
	}
	if _, err := os.Stat(runtimeState); err != nil {
		t.Fatalf("re-import wiped harness runtime state: %v", err)
	}
}

func TestFailedReimportRollbackRestoresTheExistingProfile(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	agentDir := t.TempDir()
	spec := harness{id: harnessClaude, name: "Claude Code"}
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"old-access","refreshToken":"old-refresh","accountUuid":"account-1"}}`)
	first, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, first)
	if err := commitAccountProfile(t.Context(), agentDir, first); err != nil {
		t.Fatal(err)
	}

	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"new-access","refreshToken":"new-refresh","accountUuid":"account-1"}}`)
	second, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := rollbackAccountProfile(t.Context(), agentDir, second, nil); err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join(profile.dir, ".credentials.json"))
	if err != nil {
		t.Fatalf("failed re-import erased the pre-existing profile: %v", err)
	}
	if !strings.Contains(string(copied), "old-refresh") || strings.Contains(string(copied), "new-refresh") {
		t.Fatalf("rollback credential = %q, want the pre-import token restored", copied)
	}
	state, err := readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backup != "" || state.Replacing {
		t.Fatalf("rollback state still open: %+v", state)
	}
}

func TestFailedReimportRollbackPreservesItsBackup(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	agentDir := t.TempDir()
	spec := harness{id: harnessClaude, name: "Claude Code"}
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"old-access","refreshToken":"old-refresh","accountUuid":"account-1"}}`)
	first, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAccountProfile(t.Context(), agentDir, first); err != nil {
		t.Fatal(err)
	}

	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"new-access","refreshToken":"new-refresh","accountUuid":"account-1"}}`)
	second, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, second)
	state, err := readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(agentDir, filepath.FromSlash(state.Backup))
	backupCredential, err := os.ReadFile(filepath.Join(backupDir, ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(backupDir, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if err := rollbackProfileImport(profile, state.Backup); err == nil {
		t.Fatal("rollback without a backup credential file succeeded")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "manifest.json")); err != nil {
		t.Fatalf("failed rollback destroyed its backup: %v", err)
	}
	state, err = readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backup == "" {
		t.Fatal("failed rollback closed its transaction marker before restoring every file")
	}

	writeFixtureFile(t, filepath.Join(backupDir, ".credentials.json"), string(backupCredential))
	if err := rollbackProfileImport(profile, state.Backup); err != nil {
		t.Fatalf("retrying rollback with its preserved backup: %v", err)
	}
	restored, err := os.ReadFile(filepath.Join(profile.dir, ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restored), "old-refresh") || strings.Contains(string(restored), "new-refresh") {
		t.Fatalf("rollback restored credential %s", restored)
	}
	state, err = readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backup != "" {
		t.Fatalf("completed rollback left transaction marker %+v", state)
	}
	if _, err := os.Stat(backupDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("completed rollback left backup directory: %v", err)
	}
}

func TestFailedFreshImportRollbackRemovesItsProfile(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	agentDir := t.TempDir()
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"new-access","refreshToken":"new-refresh","accountUuid":"account-1"}}`)
	credential, err := importCurrentAccount(t.Context(), harness{id: harnessClaude, name: "Claude Code"}, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, credential)
	if err := rollbackAccountProfile(t.Context(), agentDir, credential, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(profile.dir); !os.IsNotExist(err) {
		t.Fatalf("failed fresh import left live credential files behind: %v", err)
	}
}

func TestLogoutDuringAnOpenReimportRemovesTheWholeProfile(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	agentDir := t.TempDir()
	spec := harness{id: harnessClaude, name: "Claude Code"}
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"old-access","refreshToken":"old-refresh","accountUuid":"account-1"}}`)
	first, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAccountProfile(t.Context(), agentDir, first); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"new-access","refreshToken":"new-refresh","accountUuid":"account-1"}}`)
	second, err := importCurrentAccount(t.Context(), spec, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, second)
	if err := cleanupAccountProfile(t.Context(), agentDir, second, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(profile.dir); !os.IsNotExist(err) {
		t.Fatalf("explicit logout preserved an unresolved imported credential bundle: %v", err)
	}
}

func TestCommittedImportDiscardsRollbackMaterial(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	agentDir := t.TempDir()
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"new-access","refreshToken":"new-refresh","accountUuid":"account-1"}}`)
	credential, err := importCurrentAccount(t.Context(), harness{id: harnessClaude, name: "Claude Code"}, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, credential)
	state, err := readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backup == "" {
		t.Fatal("import did not open its rollback transaction")
	}
	backup := filepath.Join(agentDir, filepath.FromSlash(state.Backup))
	if err := commitAccountProfile(t.Context(), agentDir, credential); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("rollback credential copy survived commit: %v", err)
	}
	state, err = readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backup != "" || state.Replacing {
		t.Fatalf("committed state still carries rollback metadata: %+v", state)
	}
}

func TestReconciliationCommitsAnAlreadyCommittedImportWithoutWaiting(t *testing.T) {
	home := fixtureHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_SECURESTORAGE_CONFIG_DIR", "")
	agentDir := t.TempDir()
	writeFixtureFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"accessToken":"new-access","refreshToken":"new-refresh","accountUuid":"account-1"}}`)
	credential, err := importCurrentAccount(t.Context(), harness{id: harnessClaude, name: "Claude Code"}, profileRoot(agentDir))
	if err != nil {
		t.Fatal(err)
	}
	profile := profileForCredential(agentDir, credential)
	state, err := readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(agentDir, filepath.FromSlash(state.Backup))
	if state.Backup == "" {
		t.Fatal("import did not open its rollback transaction")
	}
	if err := reconcileAccountProfiles(t.Context(), agentDir, harnessClaude, []ai.Credential{credential}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("committed rollback copy survived reconciliation: %v", err)
	}
	state, err = readAccountProfileState(profile.dir)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backup != "" || state.Replacing {
		t.Fatalf("reconciled state still carries rollback metadata: %+v", state)
	}
}

func TestFailedProfileCopyKeepsExistingCredentialFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), accountRootName, harnessClaude, "digest")
	writeFixtureFile(t, filepath.Join(dir, ".credentials.json"), `{"fixture":"existing-token"}`)
	transactionState := []byte(`{"backup":"acp-accounts/claude/.rollback-copy","replacing":true}` + "\n")
	err := copyAccountProfile(dir, []profileCopy{{src: filepath.Join(t.TempDir(), "missing"), rel: ".credentials.json", required: true}}, transactionState)
	if err == nil {
		t.Fatal("missing required source did not fail")
	}
	state, stateErr := os.ReadFile(filepath.Join(dir, "state.json"))
	if stateErr != nil || !strings.Contains(string(state), ".rollback-copy") {
		t.Fatalf("crash recovery marker was not opened before copying: %q, %v", state, stateErr)
	}
	data, readErr := os.ReadFile(filepath.Join(dir, ".credentials.json"))
	if readErr != nil || !strings.Contains(string(data), "existing-token") {
		t.Fatalf("failed copy destroyed the working credential file: %q, %v", data, readErr)
	}
}

func testAccountEnv(b *bridge, key, dir string) map[string]string {
	return map[string]string{accountKeyEnv: key, accountDirEnv: dir, accountSigEnv: b.signAccount(key, dir)}
}

func TestImportedCredentialCarriesNoCoreTokenOrExpiry(t *testing.T) {
	credential := newAccountCredential(harnessClaude, accountProfile{key: "account", rel: "acp-accounts/claude/digest"}, accountIdentity{accountID: "account"}, time.Now().UTC().Format(time.RFC3339))
	if credential.Access != "" || credential.Refresh != "" || credential.HasExpires() {
		t.Fatalf("credential exposes core token material or expiry: %+v", credential)
	}
	data, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip ai.Credential
	if err := json.Unmarshal(data, &roundtrip); err != nil {
		t.Fatal(err)
	}
	if roundtrip.HasExpires() {
		t.Fatalf("expiry did not survive as absent: %s", data)
	}
}

func TestLaunchForOptionsIsolatesRoutedAccounts(t *testing.T) {
	b := &bridge{spec: harness{id: harnessClaude, name: "Claude Code"}, launch: launch{path: "agent", env: []string{"CLAUDE_CODE_EXECUTABLE=/fixture/claude"}}, accountSecret: "test"}
	firstEnv := testAccountEnv(b, "account-a", "/profile/a")
	firstEnv["CLAUDE_CONFIG_DIR"] = "/user-controlled"
	firstEnv["CLAUDE_SECURESTORAGE_CONFIG_DIR"] = "/user-controlled-secure"
	firstEnv["CUSTOM"] = "1"
	firstKey, firstLaunch, first, err := b.launchForOptions(firstEnv)
	if err != nil {
		t.Fatal(err)
	}
	secondKey, _, second, err := b.launchForOptions(testAccountEnv(b, "account-b", "/profile/b"))
	if err != nil {
		t.Fatal(err)
	}
	if first.key != "account-a" || second.key != "account-b" || firstKey == secondKey {
		t.Fatalf("accounts = %+v/%+v keys %q/%q", first, second, firstKey, secondKey)
	}
	joined := strings.Join(firstLaunch.env, "\n")
	for _, forbidden := range []string{accountKeyEnv, accountDirEnv, "CLAUDE_CONFIG_DIR=/user-controlled", "CLAUDE_SECURESTORAGE_CONFIG_DIR=/user-controlled-secure"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("harness env contains %s:\n%s", forbidden, joined)
		}
	}
	if !strings.Contains(joined, "CLAUDE_CONFIG_DIR=/profile/a") || !strings.Contains(joined, "CLAUDE_SECURESTORAGE_CONFIG_DIR=/profile/a") || !strings.Contains(joined, "CUSTOM=1") || !strings.Contains(joined, "CLAUDE_CODE_EXECUTABLE=/fixture/claude") {
		t.Fatalf("harness env missing isolation or passthrough values:\n%s", joined)
	}
}

func TestLaunchForOptionsRejectsForgedAccountHandoff(t *testing.T) {
	b := &bridge{spec: harness{id: harnessClaude, name: "Claude Code"}, accountSecret: "test"}
	for _, values := range []map[string]string{
		{accountKeyEnv: "account-a", accountDirEnv: "/profile/a"},
		{accountKeyEnv: "account-a", accountDirEnv: "/profile/a", accountSigEnv: "forged"},
	} {
		if _, _, _, err := b.launchForOptions(values); err == nil {
			t.Fatalf("forged account handoff was accepted: %+v", values)
		}
	}
}

func TestAgyLaunchUsesGeminiDirAndFileAuth(t *testing.T) {
	b := &bridge{spec: harness{id: harnessAgy, name: "Antigravity"}, launch: launch{path: "agy", args: []string{"acp"}}, accountSecret: "test"}
	_, resolved, account, err := b.launchForOptions(testAccountEnv(b, "account-a", "/profile/a"))
	if err != nil {
		t.Fatal(err)
	}
	if account.key != "account-a" {
		t.Fatalf("account = %+v", account)
	}
	args := strings.Join(resolved.args, " ")
	wantArgs := "acp --gemini-dir " + filepath.Join(string(os.PathSeparator), "profile", "a", ".gemini") + " --app-data-dir antigravity-cli"
	if !strings.Contains(args, wantArgs) {
		t.Fatalf("args = %q, want %q", args, wantArgs)
	}
	joined := strings.Join(resolved.env, "\n")
	for _, want := range []string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1", "AGY_ACP_FORCE_FILE_STORAGE=1", "SSH_TTY=omp-agy-file-auth", "SSH_CONNECTION=127.0.0.1 0 127.0.0.1 0", "AGY_CLI_DISABLE_AUTO_UPDATE=1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("env missing %s:\n%s", want, joined)
		}
	}
}

func TestCredentialArtifactPathCannotEscapeAccountRoot(t *testing.T) {
	agentDir := t.TempDir()
	outside := filepath.Join(agentDir, "outside")
	writeFixtureFile(t, filepath.Join(outside, "keep.txt"), "keep")
	credential := ai.Credential{
		Type: ai.CredentialOAuth,
		Extra: map[string]json.RawMessage{
			"acpProfile": json.RawMessage(`"acp-accounts/claude/../../outside"`),
		},
	}
	if profile := profileForCredential(agentDir, credential); profile.dir != "" {
		t.Fatalf("traversal profile resolved to %q", profile.dir)
	}
	if err := cleanupAccountProfile(t.Context(), agentDir, credential, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatalf("cleanup escaped the account root: %v", err)
	}
}

func TestCredentialDeletionRemovesProfileArtifacts(t *testing.T) {
	agentDir := t.TempDir()
	registerTestArtifactHandlers(agentDir)
	credential := ai.Credential{
		Type:      ai.CredentialOAuth,
		AccountID: "account-1",
		Extra: map[string]json.RawMessage{
			"acpAccountKey": json.RawMessage(`"account-1"`),
			"acpHarness":    json.RawMessage(`"claude"`),
			"acpProfile":    json.RawMessage(`"acp-accounts/claude/` + accountKeyDigest("account-1") + `"`),
		},
	}
	credential.ClearExpires()
	profile := profileForCredential(agentDir, credential)
	writeFixtureFile(t, filepath.Join(profile.dir, ".credentials.json"), `{"fixture":"token"}`)
	store, err := ai.OpenLocalCredentialStore(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := store.Modify(t.Context(), ai.ACPProviderPrefix+harnessClaude, func(*ai.Credential) (*ai.Credential, error) { return &credential, nil }); err != nil {
		t.Fatal(err)
	}
	removed, err := store.DeleteAccount(t.Context(), ai.ACPProviderPrefix+harnessClaude, "account-1")
	if err != nil || !removed {
		t.Fatalf("delete removed=%t err=%v", removed, err)
	}
	if _, err := os.Stat(profile.dir); !os.IsNotExist(err) {
		t.Fatalf("profile artifact survived account logout: %v", err)
	}
	writeFixtureFile(t, filepath.Join(profile.dir, ".credentials.json"), `{"fixture":"token"}`)
	if _, err := store.SaveAccount(t.Context(), ai.ACPProviderPrefix+harnessClaude, &profile.key, credential); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), ai.ACPProviderPrefix+harnessClaude); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(profile.dir); !os.IsNotExist(err) {
		t.Fatalf("profile artifact survived provider logout: %v", err)
	}
}
