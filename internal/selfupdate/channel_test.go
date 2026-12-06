package selfupdate

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestUpdateChannels observes replacement rather than the private release selector.
// Handle's saved preference is exercised by the real-binary suite.
func TestUpdateChannels(t *testing.T) {
	for _, tc := range []struct {
		name, channel, current, latest, target string
		pages                                  []string
	}{
		{"beta picks a newer beta over a stable", "beta", "1.0.0", "", "2.0.0-beta.3",
			[]string{`[{"tag_name":"v2.0.0-beta.3","prerelease":true},{"tag_name":"v1.5.0"}]`}},
		{"beta picks a newer stable over its own beta", "beta", "2.0.0-beta.10", "", "3.0.0",
			[]string{`[{"tag_name":"v3.0.0"},{"tag_name":"v2.0.0-beta.10","prerelease":true}]`}},
		{"beta upgrades a stable user to a newer beta line", "beta", "3.0.0", "", "3.1.0-beta.1",
			[]string{`[{"tag_name":"v3.0.0"},{"tag_name":"v3.1.0-beta.1","prerelease":true}]`}},
		{"beta never downgrades a stable user", "beta", "3.0.0", "", "",
			[]string{`[{"tag_name":"v3.0.0"},{"tag_name":"v2.9.0-beta.1","prerelease":true}]`}},
		{"beta never downgrades a beta user", "beta", "2.0.0-beta.10", "", "",
			[]string{`[{"tag_name":"v1.0.0"},{"tag_name":"v2.0.0-beta.9","prerelease":true}]`}},
		{"beta increments numerically across pages", "beta", "2.0.0-beta.9", "", "2.0.0-beta.10",
			[]string{`[{"tag_name":"v2.0.0-beta.9","prerelease":true},
				{"tag_name":"v9.0.0-beta.99","prerelease":true,"draft":true},
				{"tag_name":"v9.0.0-rc.1","prerelease":true},
				{"tag_name":"v1.0.0"}]`,
				`[{"tag_name":"v2.0.0-beta.10","prerelease":true}]`}},
		{"a stable release outranks its own beta line", "beta", "1.0.0", "", "2.0.0",
			[]string{`[{"tag_name":"v2.0.0"},{"tag_name":"v2.0.0-beta.5","prerelease":true}]`}},
		{"default leaves beta", "", "2.0.0-beta.10", "v1.0.0", "1.0.0", nil},
		{"explicit stable leaves beta", "stable", "2.0.0-beta.10", "v1.0.0", "1.0.0", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifact := nativeArtifact(t)
			payload := fixturePayload(t, "#!/bin/sh\necho "+tc.target+"\n")
			archive := nativeArchive(t, artifact.member, payload)
			requestedTag := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/releases/latest":
					fmt.Fprintf(w, `{"tag_name":%q}`, tc.latest)
				case r.URL.Path == "/releases":
					page, err := strconv.Atoi(r.URL.Query().Get("page"))
					if err != nil || page < 1 || page > len(tc.pages) {
						http.NotFound(w, r)
						return
					}
					if page < len(tc.pages) {
						w.Header().Set("Link", `</releases?page=2>; rel="next"`)
					}
					fmt.Fprint(w, tc.pages[page-1])
				case strings.HasSuffix(r.URL.Path, ".sha256"):
					fmt.Fprintln(w, digestOf(archive)+"  "+artifact.name)
				default:
					requestedTag <- strings.Split(r.URL.Path, "/")[3]
					_, _ = w.Write(archive)
				}
			}))
			defer server.Close()
			exe := filepath.Join(t.TempDir(), filepath.Base(nativeArtifact(t).member))
			if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := Update(Options{Version: tc.current, Channel: tc.channel, ExePath: exe,
				DownloadBase: server.URL + "/releases", ReleasesAPI: server.URL + "/releases/latest",
				Client: server.Client(), Stdout: &stdout, Stderr: &stderr})
			if code != 0 {
				t.Fatalf("Update = %d: %s", code, &stderr)
			}
			got, err := os.ReadFile(exe)
			var tag string
			select {
			case tag = <-requestedTag:
			default:
			}
			if tc.target == "" {
				if err != nil || string(got) != "old" || tag != "" || !strings.Contains(stdout.String(), "up to date") {
					t.Fatalf("binary = %q, tag = %q, stdout = %q, error = %v", got, tag, &stdout, err)
				}
				return
			}
			if err != nil || !bytes.Equal(got, payload) || tag != "v"+tc.target {
				t.Fatalf("replacement matches: %t, tag = %q, error = %v", bytes.Equal(got, payload), tag, err)
			}
		})
	}
}

// TestChannelRefusalsLeaveBinaryUntouched covers an empty release list, a
// list with no stable or beta candidate, invalid channel responses, and a
// stable endpoint accidentally serving beta.
func TestChannelRefusalsLeaveBinaryUntouched(t *testing.T) {
	for _, tc := range []struct {
		name, channel, body string
		status, wantCode    int
	}{
		{"no releases", "beta", `[]`, 200, 1},
		{"only rc releases", "beta", `[{"tag_name":"v9.0.0-rc.1","prerelease":true}]`, 200, 1},
		{"bad JSON", "beta", `{`, 200, 1},
		{"rate limit", "beta", `{}`, 403, 1},
		{"stable is not beta", "stable", `{"tag_name":"v3.0.0-beta.1","prerelease":true}`, 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			exe := filepath.Join(t.TempDir(), filepath.Base(nativeArtifact(t).member))
			if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			code := Update(Options{Version: "2.0.0-beta.10", Channel: tc.channel,
				ExePath: exe, ReleasesAPI: server.URL + "/latest", Stderr: &stderr})
			if code != tc.wantCode {
				t.Fatalf("Update = %d, want %d: %s", code, tc.wantCode, &stderr)
			}
			got, err := os.ReadFile(exe)
			if err != nil || string(got) != "old" {
				t.Fatalf("binary changed to %q: %v", got, err)
			}
		})
	}
}

// TestHandleInvalidChannel ensures typos cannot silently select stable or
// delegate a self-update to PiG's unrelated package parser.
func TestHandleInvalidChannel(t *testing.T) {
	for _, args := range [][]string{
		{"update", "--channel"}, {"upgrade", "--channel=nightly"}, {"update", "--channel="},
	} {
		var stderr bytes.Buffer
		_, handled, code := Handle(args, "1.0.0", &bytes.Buffer{}, &stderr)
		if !handled || code != 2 || !strings.Contains(stderr.String(), "stable or beta") {
			t.Fatalf("Handle(%q) = handled %v, code %d, stderr %q", args, handled, code, &stderr)
		}
	}
}
