package acp

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// runFakeQuotaCLI replies like the harness CLIs' quota commands.
func runFakeQuotaCLI(mode string, in io.Reader, out io.Writer) {
	request, err := io.ReadAll(in)
	reply := "You have used some of your quota."
	switch {
	case err != nil:
		os.Exit(1)
	case mode == "claude" && len(request) > 0:
		reply = `{"type":"system","subtype":"init"}
{"type":"control_response","response":{"subtype":"success","request_id":"ompig-usage","response":{"subscription_type":"pro","rate_limits":{"five_hour":{"utilization":81,"resets_at":"2030-01-01T10:00:00.5+00:00"},"seven_day":{"utilization":55,"resets_at":null},"seven_day_opus":null}}}}`
	case mode == "agy":
		reply = `{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.88,"reset_time":"2030-01-08T00:00:00Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":0,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`
	}
	if _, err := io.WriteString(out, reply+"\n"); err != nil {
		os.Exit(1)
	}
}

func fetchQuota(t *testing.T, mode, harnessID string) (*ai.UsageProvider, *ai.UsageReport, error) {
	t.Helper()
	t.Setenv("ACP_FAKE_QUOTA", mode)
	command := quotaCommands()[harnessID]
	provider := usageProvider("acp-"+harnessID, launch{path: os.Args[0], args: command.args}, t.TempDir(), command)
	report, err := provider.FetchUsage(t.Context(), ai.UsageFetchParams{}, ai.UsageFetchContext{})
	return provider, report, err
}

func TestClaudeQuotaComesFromTheControlResponse(t *testing.T) {
	_, report, err := fetchQuota(t, "claude", "claude")
	if err != nil || report == nil || len(report.Limits) != 2 {
		t.Fatalf("report = %+v, err = %v, want the 5 hour and 7 day limits", report, err)
	}
	fiveHour, week := report.Limits[0], report.Limits[1]
	reset := time.Date(2030, 1, 1, 10, 0, 0, 500_000_000, time.UTC).UnixMilli()
	if report.Provider != "acp-claude" || report.Metadata["planType"] != "pro" || *fiveHour.Amount.UsedFraction != 0.81 || fiveHour.Window.ID != window5h || *fiveHour.Window.ResetsAt != reset {
		t.Fatalf("5 hour limit = %+v (window %+v), metadata %v", fiveHour, fiveHour.Window, report.Metadata)
	}
	if *week.Amount.UsedFraction != 0.55 || week.Window.ID != window7d || week.Window.ResetsAt != nil {
		t.Fatalf("7 day limit = %+v (window %+v)", week, week.Window)
	}
}

func TestAgyQuotaReadsRemainingFractions(t *testing.T) {
	_, report, err := fetchQuota(t, "agy", "agy")
	if err != nil || report == nil || len(report.Limits) != 2 {
		t.Fatalf("report = %+v, err = %v, want two limits", report, err)
	}
	week, fiveHour := report.Limits[0], report.Limits[1]
	if week.Window.ID != window7d || week.Label != "Gemini Models 7 Day" || *week.Amount.Used < 11.9 || *week.Amount.Used > 12.1 {
		t.Fatalf("weekly limit = %+v", week)
	}
	if fiveHour.Window.ID != window5h || fiveHour.Status != ai.UsageStatusExhausted {
		t.Fatalf("5 hour limit = %+v", fiveHour)
	}
}

func TestUnrecognizedQuotaReplyStopsFurtherProbes(t *testing.T) {
	for _, harnessID := range []string{"claude", "agy"} {
		provider, report, err := fetchQuota(t, "old-cli", harnessID)
		if report != nil || !errors.Is(err, errNotQuotaReply) {
			t.Fatalf("%s: report = %+v, err = %v", harnessID, report, err)
		}
		// A CLI that would now answer is not started again.
		t.Setenv("ACP_FAKE_QUOTA", harnessID)
		if report, err := provider.FetchUsage(t.Context(), ai.UsageFetchParams{}, ai.UsageFetchContext{}); report != nil || !errors.Is(err, errNotQuotaReply) {
			t.Fatalf("%s probed again: report = %+v, err = %v", harnessID, report, err)
		}
	}
}
