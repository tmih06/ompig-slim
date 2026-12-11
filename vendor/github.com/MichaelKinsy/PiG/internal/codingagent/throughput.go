// Ports packages/coding-agent/src/core/throughput.ts of omp-slim.
package codingagent

import (
	"strconv"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/internal/jsstring"
	"github.com/MichaelKinsy/PiG/tui"
)

// formatThroughput is the throughput summary shown after a run in interactive mode, for example:
//
//	TPS 12.9 tok/s. out 76, in 210, cache r/w 192,256/0, total 192,542, 5.9s
//
// out is the generated tokens. in, cache r/w and total are sums over the run's assistant messages. The rate and duration use
// only each response's stream-measured durationMs, so tool execution and other time between model requests is excluded. A
// response without durationMs contributes its usage to the token totals but not to the rate, whose numerator and denominator
// must cover the same responses. It reports nothing when no measured response generated tokens or has measurable elapsed time.
func formatThroughput(messages []agent.AgentMessage) string {
	input, output, cacheRead, cacheWrite, totalTokens := 0, 0, 0, 0, 0
	measuredOutput, measuredDurationMs := 0, int64(0)
	for _, message := range messages {
		// throughput.ts skips every message whose role is not "assistant"; a message assembled without usage
		// contributes nothing.
		if message.Role() != "assistant" || message.Assistant == nil || message.Assistant.Usage == nil {
			continue
		}
		usage := message.Assistant.Usage
		input += usage.Input
		output += usage.Output
		cacheRead += usage.CacheRead
		cacheWrite += usage.CacheWrite
		totalTokens += usage.TotalTokens
		if durationMs := message.Assistant.DurationMs; durationMs != nil && *durationMs > 0 {
			measuredOutput += usage.Output
			measuredDurationMs += *durationMs
		}
	}
	elapsedSeconds := float64(measuredDurationMs) / 1000
	if measuredOutput <= 0 || elapsedSeconds <= 0 {
		return ""
	}
	tokensPerSecond := float64(measuredOutput) / elapsedSeconds
	return "TPS " + jsstring.ToFixed(tokensPerSecond, 1) + " tok/s. out " + formatThousands(output) +
		", in " + formatThousands(input) +
		", cache r/w " + formatThousands(cacheRead) + "/" + formatThousands(cacheWrite) +
		", total " + formatThousands(totalTokens) +
		", " + formatElapsedDuration(time.Duration(measuredDurationMs*int64(time.Millisecond)).Round(100*time.Millisecond))
}

// formatElapsedDuration extends time.Duration's compact format with day units; Go's default prints whole days as large hour counts.
func formatElapsedDuration(d time.Duration) string {
	const day = 24 * time.Hour
	days := d / day
	remainder := d % day
	if days == 0 {
		return remainder.String()
	}
	if remainder == 0 {
		return strconv.FormatInt(int64(days), 10) + "d"
	}
	return strconv.FormatInt(int64(days), 10) + "d " + remainder.String()
}

// formatThousands is Number.prototype.toLocaleString for an integer: comma thousands separators and a leading minus sign,
// e.g. 87432 → "87,432" and -1234 → "-1,234".
func formatThousands(n int) string {
	s := strconv.Itoa(n)
	sign := ""
	if n < 0 {
		sign, s = "-", s[1:]
	}
	if len(s) <= 3 {
		return sign + s
	}
	var b strings.Builder
	b.Grow(len(sign) + len(s) + (len(s)-1)/3)
	b.WriteString(sign)
	for i, ch := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

// showThroughput shows the throughput summary for a finished run. A run that will retry is skipped: the retried run reports
// its own responses once. Mirrors interactive-mode.ts showThroughput.
func (m *InteractiveMode) showThroughput(messages []agent.AgentMessage, willRetry bool) {
	if willRetry {
		return
	}
	line := formatThroughput(messages)
	if line == "" {
		return
	}
	m.appendChatBlock(tui.NewThemedText(func() string { return tui.ActiveTheme().Fg("dim", line) }, 1, 0))
}
