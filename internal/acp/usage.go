package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// Plan quota comes from each harness CLI's own non-model command, so the CLI
// signs the request in and ompig-slim never sees its credentials. ACP itself
// carries no quota, and a harness without such a command has no usage probe.

// quotaCommand is how one harness CLI reports its account's plan quota.
type quotaCommand struct {
	args  []string
	stdin string
	parse func(output []byte, providerID string) (*ai.UsageReport, error)
}

const (
	claudeUsageRequestID = "ompig-usage"
	window5h             = "5h"
	window7d             = "7d"
)

// quotaCommands are the harnesses that report quota without a model request.
func quotaCommands() map[string]quotaCommand {
	return map[string]quotaCommand{
		// The get_usage control request carries no prompt. Hooks and MCP servers
		// stay off so a background refresh has no side effects.
		harnessClaude: {
			args:  []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`},
			stdin: `{"type":"control_request","request_id":"` + claudeUsageRequestID + `","request":{"subtype":"get_usage"}}` + "\n",
			parse: parseClaudeUsage,
		},
		harnessAgy: {args: []string{"-p", "/usage", "--output-format", "json"}, parse: parseAgyUsage},
	}
}

// errNotQuotaReply marks output that is not an answer to the quota command.
var errNotQuotaReply = errors.New("acp: this harness CLI version does not report quota")

// UsageProviders returns a quota probe for each installed harness whose CLI
// reports one. Offline mode has none.
func (m *Manager) UsageProviders() []*ai.UsageProvider {
	m.once.Do(m.start)
	if offline(m.getenv) {
		return nil
	}
	commands := quotaCommands()
	providers := []*ai.UsageProvider{}
	for _, b := range m.bridges {
		// The ACP command may be an adapter or an override; quota is asked of
		// the CLI itself.
		if command, ok := commands[b.spec.id]; ok && b.launch.cli != "" {
			providers = append(providers, usageProvider(b, filepath.Dir(m.cache.path), command))
		}
	}
	return providers
}

func usageProvider(b *bridge, agentDir string, command quotaCommand) *ai.UsageProvider {
	// A CLI too old for the command may treat it as a prompt and spend quota,
	// so one unrecognized reply stops further probes in this process.
	unsupported := &atomic.Bool{}
	providerID := b.providerID()
	return &ai.UsageProvider{
		ID: providerID,
		// The CLI signs the ambient probe in itself. Imported accounts still
		// receive AccountKey so the same CLI runs against their isolated profile.
		SelfAuthenticated: true,
		FetchUsage: func(ctx context.Context, params ai.UsageFetchParams, _ ai.UsageFetchContext) (*ai.UsageReport, error) {
			if unsupported.Load() {
				return nil, errNotQuotaReply
			}
			spec := launch{path: b.launch.cli, args: append([]string(nil), command.args...)}
			var account accountProfile
			if params.AccountKey != nil && *params.AccountKey != "" {
				account = profileForAccount(profileRoot(agentDir), b.spec.id, *params.AccountKey)
				if err := validateProfileForProbe(b.spec, account.dir); err != nil {
					return nil, err
				}
			}
			spec = spec.forQuota(b.spec, account)
			cmd := harnessCommand(ctx, spec.path, spec.args)
			cmd.Env = mergeEnvSlice(harnessBaseEnv(os.Environ()), spec.env)
			// A neutral directory keeps project settings out of the probe.
			cmd.Dir = agentDir
			cmd.Stdin = strings.NewReader(command.stdin)
			cmd.WaitDelay = time.Second
			stderr := &tailBuffer{limit: 512}
			cmd.Stderr = stderr
			output, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("acp: %s quota: %w%s", providerID, err, stderr.hint())
			}
			report, err := command.parse(output, providerID)
			if errors.Is(err, errNotQuotaReply) {
				unsupported.Store(true)
			}
			return report, err
		},
	}
}

func validateProfileForProbe(spec harness, dir string) error {
	if !supportsAccountImport(spec.id) {
		return nil
	}
	required := filepath.Join(dir, ".credentials.json")
	if spec.id == harnessAgy {
		required = filepath.Join(dir, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	}
	if _, err := os.Stat(required); err != nil {
		return fmt.Errorf("%s account profile is missing on this machine; run /login %s again", spec.name, ai.ACPProviderPrefix+spec.id)
	}
	return nil
}

type claudeWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
	DisplayName string   `json:"display_name"`
}

type claudeRateLimits struct {
	FiveHour       *claudeWindow  `json:"five_hour"`
	SevenDay       *claudeWindow  `json:"seven_day"`
	SevenDayOpus   *claudeWindow  `json:"seven_day_opus"`
	SevenDaySonnet *claudeWindow  `json:"seven_day_sonnet"`
	ModelScoped    []claudeWindow `json:"model_scoped"`
}

// parseClaudeUsage reads the get_usage control response from Claude Code's
// stream-json output. An account without plan limits (an API key) reports none.
func parseClaudeUsage(output []byte, providerID string) (*ai.UsageReport, error) {
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(nil, len(output)+1)
	for scanner.Scan() {
		var message struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string `json:"subtype"`
				RequestID string `json:"request_id"`
				Error     string `json:"error"`
				Response  struct {
					SubscriptionType string            `json:"subscription_type"`
					RateLimits       *claudeRateLimits `json:"rate_limits"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(scanner.Bytes(), &message) != nil || message.Type != "control_response" || message.Response.RequestID != claudeUsageRequestID {
			continue
		}
		if message.Response.Subtype != "success" {
			return nil, fmt.Errorf("acp: claude quota: %s", message.Response.Error)
		}
		limits := message.Response.Response.RateLimits
		if limits == nil {
			return nil, nil
		}
		report := newQuotaReport(providerID, message.Response.Response.SubscriptionType)
		add := func(id, label, window, tier string, bucket *claudeWindow) {
			if bucket != nil && bucket.Utilization != nil {
				addQuota(report, quota{id: id, label: label, window: window, tier: tier, used: *bucket.Utilization / 100, resetsAt: bucket.ResetsAt})
			}
		}
		add("claude:5h", "Claude 5 Hour", window5h, "", limits.FiveHour)
		add("claude:7d", "Claude 7 Day", window7d, "", limits.SevenDay)
		for _, model := range limits.ModelScoped {
			add("claude:7d:"+model.DisplayName, "Claude 7 Day ("+model.DisplayName+")", window7d, model.DisplayName, &model)
		}
		if len(limits.ModelScoped) == 0 {
			add("claude:7d:opus", "Claude 7 Day (Opus)", window7d, "opus", limits.SevenDayOpus)
			add("claude:7d:sonnet", "Claude 7 Day (Sonnet)", window7d, "sonnet", limits.SevenDaySonnet)
		}
		return nonEmpty(report), nil
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("acp: claude quota: %w", err)
	}
	return nil, errNotQuotaReply
}

// parseAgyUsage reads `agy -p /usage --output-format json`. Models share quota
// within a group, and an account may have several groups.
func parseAgyUsage(output []byte, providerID string) (*ai.UsageReport, error) {
	var reply struct {
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID                string   `json:"id"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(output, &reply); err != nil {
		return nil, errNotQuotaReply
	}
	if reply.Command.Name != "usage" {
		if reply.Status != "" || reply.Error != "" {
			message := strings.TrimSpace(reply.Error)
			if message == "" {
				message = "harness command failed"
			}
			return nil, fmt.Errorf("acp: agy quota: %s", message)
		}
		return nil, errNotQuotaReply
	}
	report := newQuotaReport(providerID, "")
	for _, group := range reply.Command.Data.Groups {
		for _, bucket := range group.Buckets {
			if bucket.RemainingFraction == nil {
				continue
			}
			window := bucket.Window
			if window == "weekly" {
				window = window7d
			}
			label := "5 Hour"
			if window == window7d {
				label = "7 Day"
			} else if window != window5h {
				label = window
			}
			addQuota(report, quota{id: "agy:" + bucket.ID, label: group.Name + " " + label, window: window, tier: group.Name, used: 1 - *bucket.RemainingFraction, resetsAt: bucket.ResetTime})
		}
	}
	return nonEmpty(report), nil
}

// quota is one window of a harness's plan limits. used is a fraction and
// resetsAt an RFC 3339 time, empty when unknown.
type quota struct {
	id, label, window, tier, resetsAt string
	used                              float64
}

func newQuotaReport(providerID, plan string) *ai.UsageReport {
	report := &ai.UsageReport{Provider: providerID, FetchedAt: time.Now().UnixMilli()}
	if plan != "" {
		report.Metadata = map[string]any{"planType": plan}
	}
	return report
}

// nonEmpty is nil for a report without limits, which reads as "no usage".
func nonEmpty(report *ai.UsageReport) *ai.UsageReport {
	if len(report.Limits) == 0 {
		return nil
	}
	return report
}

func addQuota(report *ai.UsageReport, q quota) {
	// Harness CLI output is external data even when it is numeric: clamp a
	// malformed fraction before it becomes routing or prompt-bar state.
	q.used = max(0, min(1, q.used))
	window := &ai.UsageWindow{ID: q.window, Label: q.window}
	switch q.window {
	case window5h:
		window.Label, window.DurationMs = "5 Hour", new((5 * time.Hour).Milliseconds())
	case window7d:
		window.Label, window.DurationMs = "7 Day", new((7 * 24 * time.Hour).Milliseconds())
	}
	if reset, err := time.Parse(time.RFC3339, q.resetsAt); err == nil && reset.UnixMilli() > 0 {
		window.ResetsAt = new(reset.UnixMilli())
	}
	status := ai.UsageStatusOK
	if q.used >= 1 {
		status = ai.UsageStatusExhausted
	} else if q.used >= 0.9 {
		status = ai.UsageStatusWarning
	}
	report.Limits = append(report.Limits, ai.UsageLimit{
		ID:     q.id,
		Label:  q.label,
		Scope:  ai.UsageScope{Provider: report.Provider, WindowID: q.window, Tier: q.tier},
		Window: window,
		Amount: ai.UsageAmount{Unit: ai.UsageUnitPercent, Used: new(q.used * 100), Limit: new(100.0), UsedFraction: new(q.used)},
		Status: status,
	})
}
