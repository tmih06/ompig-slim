package codingagent

import (
	"context"

	"github.com/MichaelKinsy/PiG/ai"
)

// ProfileLoginOption adds a storage-backend setup and disconnect flow to /login
// and /logout, without registering a model provider or saving its secret in
// synchronized credentials. Login runs on the joined dialog worker and must
// honor prompt cancellation. HasSavedConnection reports whether a device-local
// saved connection exists, and Logout disconnects it without contacting the
// remote store or deleting synchronized preferences or local credentials.
type ProfileLoginOption struct {
	ID                 string
	Name               string
	Login              func(context.Context, string, ai.AuthInteraction) error
	HasSavedConnection func(string) (bool, error)
	Logout             func(context.Context, string) (string, error)
}

// ProfileLogin is installed by the embedding CLI before interactive startup.
// It must not be changed while a dialog or runtime is running.
var ProfileLogin *ProfileLoginOption

// SyncedDocuments is installed by the embedding CLI before interactive startup,
// beside ProfileLogin, and read once when a mode begins. A receive means the
// embedder's synchronization worker rewrote a profile document; the mode then
// re-reads the configuration it loaded. The sender re-reads from disk, so a
// coalesced signal costs one redundant read and must never be sent as lost
// information. Nil leaves configuration immutable until /reload, as upstream.
var SyncedDocuments <-chan struct{}

// SyncConflicts carries embedder-owned profile conflicts to the interactive
// owner loop. Values must implement SyncConflict; nil disables the dialog.
var SyncConflicts <-chan any

// SyncConflict is the small UI-independent contract used by a synchronizer.
type SyncConflict interface {
	ConflictName() string
	ResolveConflict(string) error
}
