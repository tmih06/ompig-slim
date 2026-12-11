package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"ompig-slim/internal/privatefs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

const (
	LoginProviderID   = "remote-ompig-slim-broker"
	LoginProviderName = "Remote ompig-slim broker"
	connectionFile    = "remote-broker.json"
)

// connection is device-local bootstrap configuration, deliberately excluded
// from sharedFiles() and the credential snapshot so the sync secret never syncs.
type connection struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

// Environment variables that configure the connection. They exist for
// unattended clients: a container, a CI job, or a machine provisioned by
// configuration management, none of which can answer the login dialog.
const (
	// EnvURL is the broker origin. Setting it selects environment configuration
	// and overrides a saved connection, because an explicit value in the
	// environment is a deliberate choice for this process.
	EnvURL = "OMPIG_BROKER_URL"
	// EnvToken is the shared secret. Its meaning depends on what else is set: with
	// EnvURL it completes an environment connection, alone it rotates the secret of
	// the saved URL, and with EnvTokenFile it is ignored.
	EnvToken = "OMPIG_BROKER_TOKEN"
	// EnvTokenFile names a file holding the secret, for deployments that mount a
	// secret as a file rather than an environment variable. The filename form keeps
	// the value out of `docker inspect` and a process's environment.
	EnvTokenFile = "OMPIG_BROKER_TOKEN_FILE"
)

// loadConnection resolves the connection from the environment, then the saved
// login. Precedence, in order:
//
//  1. EnvURL plus a secret (EnvToken or EnvTokenFile): a complete override for
//     this process, which never borrows the saved secret.
//  2. EnvToken or EnvTokenFile alone: the saved URL with a rotated secret.
//  3. The saved login file.
//
// A file that cannot be read is an error rather than an empty secret: a client
// configured to read a mounted secret must fail loudly when the mount is missing,
// not silently fall back to the saved connection.
func loadConnection(dir string) (connection, error) {
	secret, err := environmentSecret()
	if err != nil {
		return connection{}, err
	}
	if endpoint := os.Getenv(EnvURL); endpoint != "" {
		return connection{URL: endpoint, Secret: secret}, nil
	}
	data, err := readLocal(filepath.Join(dir, connectionFile))
	if err != nil {
		return connection{}, err
	}
	if data == nil {
		return connection{}, nil
	}
	var saved connection
	if err = json.Unmarshal(data, &saved); err != nil {
		return saved, errors.New("invalid local broker connection file")
	}
	if saved.URL == "" {
		return saved, errors.New("local broker connection has no URL")
	}
	if secret != "" {
		saved.Secret = secret
	}
	return saved, nil
}

// HasConfiguredConnection reports whether broker state (via environment override
// or saved connection file) makes the hosted vault the authoritative credential
// store. A read or parse error is treated as configured: with authority unknown,
// callers must not use stale local rows to delete machine-local credential artifacts.
func HasConfiguredConnection(dir string) bool {
	saved, err := loadConnection(dir)
	return err != nil || saved.URL != ""
}

// environmentSecret reads the secret from EnvToken or, when set, EnvTokenFile.
// The file form wins because an operator mounting a secret is rotating it without
// changing the process definition. Surrounding whitespace is trimmed: a secret
// written with a trailing newline is the normal case for a mounted file.
func environmentSecret() (string, error) {
	if path := strings.TrimSpace(os.Getenv(EnvTokenFile)); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read broker secret file: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	return os.Getenv(EnvToken), nil
}

// newClient validates connection details without fetching or changing shared
// state; both startup and the login verification use the same URL constraints.
func newClient(dir string, saved connection) (*Client, error) {
	if strings.TrimSpace(saved.Secret) == "" {
		return nil, errors.New("broker secret is required")
	}
	u, err := url.Parse(saved.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return nil, errors.New("broker URL must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return &Client{base: u.Scheme + "://" + u.Host, token: saved.Secret, dir: dir, http: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Login prompts for a URL and masked secret through the existing login dialog.
// It verifies bearer access without uploading/downloading profile state, then
// atomically saves a private local connection. Cancellation or failed validation
// leaves any previous connection intact. Activation occurs at the next startup
// to avoid replacing a running runtime's credential store discovery.
func Login(ctx context.Context, dir string, interaction ai.AuthInteraction) error {
	endpoint, err := interaction.Prompt(ctx, ai.AuthTextPrompt{Message: "Broker URL", Placeholder: "https://sync.example.com"})
	if err != nil {
		return err
	}
	secret, err := interaction.Prompt(ctx, ai.AuthSecretPrompt{Message: "Broker secret"})
	if err != nil {
		return err
	}
	client, err := newClient(dir, connection{URL: strings.TrimSpace(endpoint), Secret: secret})
	if err != nil {
		return err
	}
	var item item
	if err = client.request(ctx, http.MethodGet, "/v1/items/settings.json", "", nil, &item); err != nil {
		return fmt.Errorf("could not verify broker connection: %w", err)
	}
	if err = context.Cause(ctx); err != nil {
		return err
	}
	data, err := json.Marshal(connection{URL: client.base, Secret: secret})
	if err != nil {
		return err
	}
	if err = privatefs.EnsurePrivateDir(client.dir); err != nil {
		return err
	}
	return replaceFile(filepath.Join(client.dir, connectionFile), data)
}

// HasSavedConnection reports whether a device-local saved broker connection file
// exists under dir. Connections supplied solely via environment variables are
// not device-local files and return false.
func HasSavedConnection(dir string) (bool, error) {
	if strings.TrimSpace(dir) == "" {
		return false, nil
	}
	data, err := readLocal(filepath.Join(dir, connectionFile))
	if err != nil {
		return false, err
	}
	return data != nil, nil
}

// disconnectResult describes the outcome of removing the device-local saved
// broker connection.
type disconnectResult struct {
	Removed      bool
	EnvOverrides []string
}

// Message formats the user-facing status for a profile logout, noting restart
// semantics and any environment overrides that still keep broker configuration active.
func (r disconnectResult) Message() string {
	if len(r.EnvOverrides) > 0 {
		prefix := "No saved " + LoginProviderName + " connection was present, and"
		if r.Removed {
			prefix = "Removed saved " + LoginProviderName + " connection, but"
		}
		return fmt.Sprintf("%s broker environment overrides remain set (%s). Unset them and restart ompig-slim before local credential-store discovery takes effect.", prefix, strings.Join(r.EnvOverrides, ", "))
	}
	if r.Removed {
		return fmt.Sprintf("Disconnected %s (removed saved local connection). Synchronized preferences and pre-existing local credentials were kept; restart ompig-slim before the new credential-store discovery takes effect.", LoginProviderName)
	}
	return fmt.Sprintf("No saved %s connection was present. Restart ompig-slim if needed before the new credential-store discovery takes effect.", LoginProviderName)
}

// activeEnvOverrides returns the sorted names (never values) of broker
// environment overrides currently set in the process environment.
func activeEnvOverrides() []string {
	var overrides []string
	if os.Getenv(EnvURL) != "" {
		overrides = append(overrides, EnvURL)
	}
	if os.Getenv(EnvToken) != "" {
		overrides = append(overrides, EnvToken)
	}
	if strings.TrimSpace(os.Getenv(EnvTokenFile)) != "" {
		overrides = append(overrides, EnvTokenFile)
	}
	return overrides
}

// disconnect removes the device-local saved broker connection and its secret
// without contacting the broker or modifying synchronized preferences or local
// credentials. Repeated calls and missing connections are safe no-ops.
func disconnect(ctx context.Context, dir string) (disconnectResult, error) {
	if ctx != nil {
		if err := context.Cause(ctx); err != nil {
			return disconnectResult{}, fmt.Errorf("disconnect broker: %w", err)
		}
	}
	if strings.TrimSpace(dir) == "" {
		return disconnectResult{EnvOverrides: activeEnvOverrides()}, nil
	}
	removed, err := removeSavedConnection(filepath.Join(dir, connectionFile))
	if err != nil {
		return disconnectResult{}, err
	}
	return disconnectResult{
		Removed:      removed,
		EnvOverrides: activeEnvOverrides(),
	}, nil
}

// Logout removes the device-local saved broker connection for /logout and
// returns the user-facing status message.
func Logout(ctx context.Context, dir string) (string, error) {
	result, err := disconnect(ctx, dir)
	if err != nil {
		return "", err
	}
	return result.Message(), nil
}
