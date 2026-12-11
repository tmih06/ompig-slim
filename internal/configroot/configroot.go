// Package configroot resolves the per-user configuration root this program
// shares with PiG and Pi.
//
// The root is the directory that holds `settings.json`, `sessions/`, `state/`,
// and the install marker. Resolution itself has one owner — PiG's public
// coding.ResolveConfigRoot, including PIG_HOME and tilde expansion — and this
// package is the error-returning leaf own packages import, so the agent state
// and the installer marker cannot disagree about where the root is.
package configroot

import "github.com/MichaelKinsy/PiG/coding"

// Dir returns the configuration root: PIG_HOME (with a leading ~ or ~/
// expanded) when set, else ~/.pi. It reports an error only when the home
// directory is needed and cannot be resolved.
func Dir() (string, error) {
	return coding.ResolveConfigRoot()
}
