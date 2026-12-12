package extension

import "context"

// OnContextReadOnly registers a context handler that may inspect messages and
// return a replacement list, but must not mutate the input list or anything
// reachable from its messages. Hosts with the read-only path can avoid the
// defensive deep copy ordinary context handlers require. Hosts without it use
// ordinary dispatch, preserving the same behavior with the ordinary copy.
func OnContextReadOnly(api API, handler func(context.Context, ContextEvent) (ContextEventResult, error)) func() {
	if readOnly, ok := api.(interface {
		OnContextReadOnly(func(context.Context, ContextEvent) (ContextEventResult, error)) func()
	}); ok {
		return readOnly.OnContextReadOnly(handler)
	}
	return api.OnContext(handler)
}
