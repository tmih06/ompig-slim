// Package appinit owns composition-root decisions shared by the binaries:
// which invocations need broker-backed credentials at startup. It imports
// nothing else of ours, so both binaries (and tests) read one predicate
// instead of copying it in two formulations.
package appinit

import "slices"

const durableCommand = "durable"

// BrokerStartupNeeded reports whether normal CLI execution can use
// broker-backed credentials. These fast paths are handled without opening
// the configured broker.
func BrokerStartupNeeded(args []string) bool {
	if len(args) > 0 && args[0] == durableCommand && (len(args) < 2 || !runsWork(args[1])) {
		return false
	}
	if slices.Contains(args, "--offline") || slices.Contains(args, "--version") || slices.Contains(args, "-v") || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return false
	}
	return len(args) == 0 || args[0] != "diagnose"
}

// DurableRunsWork reports whether full command arguments name a durable
// subcommand that executes work and therefore needs broker-backed credentials.
// The nightshift worker gates its broker startup on exactly this, without the
// fast-path flag scan [BrokerStartupNeeded] applies to the main binary's full
// argument list. The first-token check lives here because values such as
// `--name run` must not be mistaken for the durable command.
func DurableRunsWork(args []string) bool {
	return len(args) > 1 && args[0] == durableCommand && runsWork(args[1])
}

// runsWork reports whether a durable subcommand executes work (and therefore
// needs credentials). It is the one place that spells the executable durable
// commands for startup purposes; the workdesk's own command table remains
// the authority for parsing them.
func runsWork(command string) bool {
	return command == "run" || command == "resume"
}

// ArtifactMaintenanceNeeded reports whether startup may inspect local
// credentials to collect machine-local artifacts. Version, help, and non-run
// durable fast paths never pay for credential storage.
func ArtifactMaintenanceNeeded(args []string) bool {
	if len(args) > 0 && args[0] == durableCommand && !DurableRunsWork(args) {
		return false
	}
	return !slices.Contains(args, "--version") && !slices.Contains(args, "-v") && !slices.Contains(args, "--help") && !slices.Contains(args, "-h")
}
