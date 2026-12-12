// Package goal re-exports the native goal state machine used by PiG's built-in
// goal tool. Keep this package as the ompig-slim import surface for extension
// lifecycle code and tests.
package goal

import native "github.com/MichaelKinsy/PiG/coding/goal"

type Status = native.Status

const (
	StatusActive     = native.StatusActive
	StatusPaused     = native.StatusPaused
	StatusComplete   = native.StatusComplete
	BlockerThreshold = native.BlockerThreshold
)

type (
	State   = native.State
	Tracker = native.Tracker
)

func New() *Tracker                     { return native.New() }
func TrackerForCWD(cwd string) *Tracker { return native.TrackerForCWD(cwd) }
