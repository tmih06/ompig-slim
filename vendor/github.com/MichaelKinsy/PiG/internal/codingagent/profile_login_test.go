package codingagent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
)

// TestProfileLoginSelector checks the native /login list, autocomplete and direct
// slash-command routing without registering a synthetic inference provider.
func TestProfileLoginSelector(t *testing.T) {
	previous := ProfileLogin
	t.Cleanup(func() { ProfileLogin = previous })
	ProfileLogin = &ProfileLoginOption{ID: "remote-ompig-slim-broker", Name: "Remote ompig-slim broker", Login: func(context.Context, string, ai.AuthInteraction) error { return nil }}
	m := &InteractiveMode{}
	m.opts.AgentDir = t.TempDir()
	options := m.getLoginProviderOptions(false)
	index := slices.IndexFunc(options, func(p tui.OAuthProvider) bool { return p.ID == ProfileLogin.ID })
	if index < 0 || options[index].AuthType != "profile" || options[index].Name != ProfileLogin.Name {
		t.Fatal("missing profile login entry")
	}
	if tui.FormatAuthSelectorProviderType(options[index].AuthType) != "profile sync" {
		t.Fatal("profile login mislabelled as model authentication")
	}
	if len(m.loginArgCompletions(ProfileLogin.ID)) != 1 {
		t.Fatal("missing slash-command completion")
	}
	var selected tui.OAuthProvider
	sc := &SlashContext{Args: ProfileLogin.ID, LoginProviders: func() []tui.OAuthProvider { return options }, StartProviderLogin: func(p tui.OAuthProvider) error { selected = p; return nil }}
	if err := handleLoginCommand(sc); err != nil {
		t.Fatal(err)
	}
	if selected.ID != ProfileLogin.ID || selected.AuthType != "profile" {
		t.Fatal("direct /login did not select storage setup")
	}
}

// TestProfileLogoutSelectorVisibility verifies that /logout lists the profile
// entry only when a device-local saved connection exists, labels it as profile
// sync, and still surfaces it when the credential store is unreachable.
func TestProfileLogoutSelectorVisibility(t *testing.T) {
	previous := ProfileLogin
	t.Cleanup(func() { ProfileLogin = previous })

	connected := false
	ProfileLogin = &ProfileLoginOption{
		ID:                 "remote-ompig-slim-broker",
		Name:               "Remote ompig-slim broker",
		HasSavedConnection: func(string) (bool, error) { return connected, nil },
		Logout:             func(context.Context, string) (string, error) { return "disconnected", nil },
	}
	m := &InteractiveMode{}
	m.opts.AgentDir = t.TempDir()

	// Not connected -> excluded from /logout options.
	options, err := m.getLogoutProviderOptions()
	if err != nil {
		t.Fatalf("getLogoutProviderOptions(disconnected): %v", err)
	}
	if slices.ContainsFunc(options, func(p tui.OAuthProvider) bool { return p.ID == ProfileLogin.ID }) {
		t.Fatalf("unexpected profile option when disconnected: %+v", options)
	}

	// Connected -> included as profile sync even when alone.
	connected = true
	options, err = m.getLogoutProviderOptions()
	if err != nil {
		t.Fatalf("getLogoutProviderOptions(connected): %v", err)
	}
	index := slices.IndexFunc(options, func(p tui.OAuthProvider) bool { return p.ID == ProfileLogin.ID })
	if index < 0 || options[index].AuthType != "profile" || options[index].Name != ProfileLogin.Name {
		t.Fatalf("missing profile logout entry: %+v", options)
	}
	if tui.FormatAuthSelectorProviderType(options[index].AuthType) != "profile sync" {
		t.Fatalf("profile logout mislabelled: %q", options[index].AuthType)
	}

	// Unreachable/broken store while a local saved connection exists still allows
	// disconnecting the broker, whereas without a saved connection it errors.
	prevFactory := ai.CredentialStoreFactory
	t.Cleanup(func() { ai.CredentialStoreFactory = prevFactory })
	ai.CredentialStoreFactory = func(string) (ai.ApplicationCredentialStore, error) {
		return nil, errors.New("broker unreachable")
	}
	options, err = m.getLogoutProviderOptions()
	if err != nil || len(options) != 1 || options[0].ID != ProfileLogin.ID {
		t.Fatalf("expected profile fallback when store fails: options=%+v err=%v", options, err)
	}
	connected = false
	if _, err := m.getLogoutProviderOptions(); err == nil {
		t.Fatal("expected store error when no saved profile connection exists")
	}
}

// TestProfileLogoutCommandFlow checks cancellation and confirmation behavior
// through both handleLogoutCommand and the async interactive logout path.
func TestProfileLogoutCommandFlow(t *testing.T) {
	previous := ProfileLogin
	t.Cleanup(func() { ProfileLogin = previous })

	dir := t.TempDir()
	logoutCalls := 0
	ProfileLogin = &ProfileLoginOption{
		ID:                 "remote-ompig-slim-broker",
		Name:               "Remote ompig-slim broker",
		HasSavedConnection: func(string) (bool, error) { return true, nil },
		Logout: func(_ context.Context, agentDir string) (string, error) {
			if agentDir != dir {
				t.Fatalf("agentDir = %q, want %q", agentDir, dir)
			}
			logoutCalls++
			return "Disconnected Remote ompig-slim broker; restart ompig-slim before the new credential-store discovery takes effect.", nil
		},
	}
	m := &InteractiveMode{
		opts:          InteractiveModeOptions{AgentDir: dir},
		chatContainer: tui.NewContainer(),
		uiTaskCh:      make(chan func(), 8),
	}
	options, err := m.getLogoutProviderOptions()
	if err != nil || len(options) != 1 {
		t.Fatalf("getLogoutProviderOptions: %+v %v", options, err)
	}

	// Esc cancellation changes nothing.
	var status string
	scCancel := &SlashContext{
		LogoutProviders:      func() ([]tui.OAuthProvider, error) { return options, nil },
		SelectAuthProvider:   func(string, []tui.OAuthProvider, string) (tui.OAuthProvider, bool) { return tui.OAuthProvider{}, false },
		LogoutAccounts:       func(string) ([]ai.CredentialAccountInfo, error) { t.Fatal("LogoutAccounts called"); return nil, nil },
		SelectLogoutAccount:  func(tui.OAuthProvider, []ai.CredentialAccountInfo) (ai.CredentialAccountInfo, bool) { return ai.CredentialAccountInfo{}, false },
		LogoutAccount:        func(ai.CredentialAccountInfo) (bool, error) { return false, nil },
		Logout:               func(string) error { t.Fatal("provider logout called"); return nil },
		LogoutProfile:        func(p tui.OAuthProvider) (string, error) { return m.runProfileLogout(t.Context(), p) },
		ShowStatus:           func(msg string) { status = msg },
	}
	if err := handleLogoutCommand(scCancel); err != nil {
		t.Fatal(err)
	}
	if logoutCalls != 0 || status != "" {
		t.Fatalf("cancel mutated state: calls=%d status=%q", logoutCalls, status)
	}

	// Confirming runs profile logout without touching LogoutAccounts or Logout.
	scConfirm := &SlashContext{
		LogoutProviders:      scCancel.LogoutProviders,
		SelectAuthProvider:   func(string, []tui.OAuthProvider, string) (tui.OAuthProvider, bool) { return options[0], true },
		LogoutAccounts:       scCancel.LogoutAccounts,
		SelectLogoutAccount:  scCancel.SelectLogoutAccount,
		LogoutAccount:        scCancel.LogoutAccount,
		Logout:               scCancel.Logout,
		LogoutProfile:        scCancel.LogoutProfile,
		ShowStatus:           func(msg string) { status = msg },
	}
	if err := handleLogoutCommand(scConfirm); err != nil {
		t.Fatal(err)
	}
	if logoutCalls != 1 || !strings.Contains(status, "restart") {
		t.Fatalf("confirm did not disconnect: calls=%d status=%q", logoutCalls, status)
	}

	// Async interactive path runs profile logout off the caller and posts status to uiTaskCh.
	m.logoutInFlight.Store(true)
	finished := false
	m.selectInteractiveLogoutProvider(t.Context(), scConfirm, options, func() { finished = true })
	m.backgroundTasks.Wait()
	task := <-m.uiTaskCh
	task()
	if !finished || logoutCalls != 2 || !strings.Contains(m.lastStatusMessage, "restart") {
		t.Fatalf("async profile logout failed: finished=%v calls=%d status=%q", finished, logoutCalls, m.lastStatusMessage)
	}
}
