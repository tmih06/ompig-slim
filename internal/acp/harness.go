package acp

import (
	"os"
	"os/exec"
	"strings"
)

// harness is a coding agent CLI ompig-slim can drive over ACP. Detection only
// looks for executables on PATH; it never reads the harness's credentials.
type harness struct {
	// id is the provider suffix: provider "acp-" + id.
	id   string
	name string
	// cli is the harness's own executable, which must be installed.
	cli string
	// args start its native ACP server, when it has one.
	args []string
	// adapter is the ACP adapter executable for a CLI without a native server,
	// and adapterPackage the npm package that provides it through npx.
	adapter, adapterPackage string
	// cliEnv names the variable that points the adapter at the installed CLI.
	cliEnv string
}

// acpSubcommand starts the native ACP server of the CLIs that have one.
const acpSubcommand = "acp"

// supportedHarnesses are the coding agents ompig-slim can drive, in display order.
func supportedHarnesses() []harness {
	return []harness{
		{id: "claude", name: "Claude Code", cli: "claude", adapter: "claude-agent-acp", adapterPackage: "@agentclientprotocol/claude-agent-acp", cliEnv: "CLAUDE_CODE_EXECUTABLE"},
		{id: "codex", name: "Codex", cli: "codex", adapter: "codex-acp", adapterPackage: "@zed-industries/codex-acp"},
		{id: "agy", name: "Antigravity", cli: "agy", args: []string{acpSubcommand}},
		{id: "devin", name: "Devin", cli: "devin", args: []string{acpSubcommand}},
		{id: "opencode", name: "OpenCode", cli: "opencode", args: []string{acpSubcommand}},
	}
}

// overrideVariable names the environment variable that replaces a harness's
// ACP command line, for example OMPIG_ACP_CLAUDE="/opt/bin/claude-agent-acp".
func (h harness) overrideVariable() string { return "OMPIG_ACP_" + strings.ToUpper(h.id) }

// detect returns how to start the harness's ACP server, or false when the
// harness is not installed. lookPath is exec.LookPath outside tests.
func (h harness) detect(lookPath func(string) (string, error), getenv func(string) string) (launch, bool) {
	if fields := strings.Fields(getenv(h.overrideVariable())); len(fields) > 0 {
		path, err := lookPath(fields[0])
		if err != nil {
			return launch{}, false
		}
		return launch{path: path, args: fields[1:]}, true
	}
	cli, err := lookPath(h.cli)
	if err != nil {
		return launch{}, false
	}
	if h.adapter == "" {
		return launch{path: cli, args: h.args}, true
	}
	env := []string{}
	if h.cliEnv != "" {
		env = append(env, h.cliEnv+"="+cli)
	}
	if adapter, err := lookPath(h.adapter); err == nil {
		return launch{path: adapter, env: env}, true
	}
	npx, err := lookPath("npx")
	if err != nil {
		return launch{}, false
	}
	return launch{path: npx, args: []string{"--yes", h.adapterPackage}, env: env}, true
}

// detectInstalled returns the installed harnesses and their ACP commands.
func detectInstalled() ([]harness, []launch) {
	found, commands := []harness{}, []launch{}
	for _, h := range supportedHarnesses() {
		if command, ok := h.detect(exec.LookPath, os.Getenv); ok {
			found = append(found, h)
			commands = append(commands, command)
		}
	}
	return found, commands
}
