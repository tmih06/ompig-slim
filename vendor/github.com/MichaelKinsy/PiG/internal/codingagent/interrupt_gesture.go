package codingagent

import "time"

const interruptGestureWindow = 500 * time.Millisecond

type interruptGestureKey int

const (
	interruptGestureEscape interruptGestureKey = iota
	interruptGestureCtrlC
)

// interruptGesture is the run-scoped double-press state for interrupting work.
// ompig-slim product divergence: the owner loop mutates it; run prevents a press in one turn from confirming in another.
// A zero at means no press is armed.
type interruptGesture struct {
	key interruptGestureKey
	at  time.Time
	run uint64
}

func (g *interruptGesture) arm(key interruptGestureKey, run uint64, at time.Time) {
	g.key = key
	g.at = at
	g.run = run
}

func (g *interruptGesture) live(run uint64, at time.Time) bool {
	if g.at.IsZero() || g.run != run {
		return false
	}
	elapsed := at.Sub(g.at)
	return elapsed >= 0 && elapsed < interruptGestureWindow
}

func (g *interruptGesture) confirm(key interruptGestureKey, run uint64, at time.Time) bool {
	if !g.live(run, at) || g.key != key {
		return false
	}
	g.reset()
	return true
}

func (g *interruptGesture) reset() {
	*g = interruptGesture{}
}
