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
type interruptGesture struct {
	key   interruptGestureKey
	at    time.Time
	run   uint64
	armed bool
}

func (g *interruptGesture) arm(key interruptGestureKey, run uint64, at time.Time) {
	g.key = key
	g.at = at
	g.run = run
	g.armed = true
}

func (g *interruptGesture) confirm(key interruptGestureKey, run uint64, at time.Time) bool {
	elapsed := at.Sub(g.at)
	if !g.armed || g.key != key || g.run != run || elapsed < 0 || elapsed >= interruptGestureWindow {
		return false
	}
	g.reset()
	return true
}

func (g *interruptGesture) active(run uint64, at time.Time) (interruptGestureKey, bool) {
	elapsed := at.Sub(g.at)
	if !g.armed || g.run != run || elapsed < 0 || elapsed >= interruptGestureWindow {
		return 0, false
	}
	return g.key, true
}

func (g *interruptGesture) reset() {
	*g = interruptGesture{}
}
