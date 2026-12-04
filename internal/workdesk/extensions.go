package workdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/MichaelKinsy/PiG/durable"
)

// Extension is the host-facing worker policy contract. Build produces the PiG
// durable extension installed only for a workdesk that selected this ID;
// Project derives the receipt's extension-owned view of one committed turn.
// Both are optional individually, but an extension without an ID selects
// nothing. The plain host carries no extension: neither worker tools nor
// worker prompt sections load, and nothing contacts a controller.
type Extension struct {
	ID      string
	Build   func(requestID string) *durable.Extension
	Project func(context.Context, CommittedTurn) (Projection, error)
}

// CommittedTurn is the projection input of one submission: a read-only view of
// the canonical store, the immutable assignment request ID, and the settled
// record of the turn the receipt reports. Projection must derive from the
// submission's own transcript position, never from the newest document in the
// store, so a receipt cannot show a later turn's state.
type CommittedTurn struct {
	Store      CommittedReader
	RequestID  string
	Submission durable.SubmissionRecord
}

// CommittedReader is the read side of PiG's canonical store projection needs.
// It admits no mutation: a projection observes committed state and writes
// nothing.
type CommittedReader interface {
	Entry(ctx context.Context, id durable.EntryId) (*durable.EntryAt, error)
	ScanEntries(ctx context.Context, query durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error)
	FindDocument(ctx context.Context, address durable.DocumentAddress, at durable.DocumentPoint) (*durable.DocumentRecord, error)
	Document(ctx context.Context, id durable.DocumentId, at durable.DocumentPoint) (*durable.StoredDocument, error)
}

// Projection is the extension-owned part of one receipt. Status replaces the
// receipt status of a non-resident assignment when set; a resident assignment
// keeps the underlying submission status because its worker stays alive for
// the answer. Question fills the receipt's generic question field. Fields are
// flattened into the receipt JSON; keys colliding with a canonical receipt
// field are dropped rather than overriding it.
type Projection struct {
	Status   string
	Question string
	Fields   map[string]json.RawMessage
}

// validate refuses a half-specified extension before any state is written.
func validateExtensionContract(ext Extension) error {
	if ext.ID == "" && (ext.Build != nil || ext.Project != nil) {
		return errors.New("extension without an ID")
	}
	return nil
}

// requireRegistered resolves the extension one pinned workdesk must run or
// inspect with. An empty pin needs nothing. A pin the binary does not carry,
// or a different one than it carries, fails clearly before inference or
// storage work starts.
func requireRegistered(pin string, ext Extension) (Extension, error) {
	if pin == "" {
		return Extension{}, nil
	}
	if ext.ID == "" {
		return Extension{}, fmt.Errorf("extension %q is required by this workdesk but not registered in this binary", pin)
	}
	if ext.ID != pin {
		return Extension{}, fmt.Errorf("extension mismatch: workdesk requires %q but this binary registered %q", pin, ext.ID)
	}
	return ext, nil
}

// selectedForExecution is the extension a run or resume executes with. A
// version 1 assignment never selected one and stays plain; a version 2
// assignment executes only with its pin.
func selectedForExecution(job assignment, ext Extension) (Extension, error) {
	if job.Version != 2 {
		return Extension{}, nil
	}
	return requireRegistered(job.Extension, ext)
}

// selectedForInspection resolves projection for read-only status. A pinned
// assignment projects through its pin; a --extension flag naming a different
// ID is a mismatch. An unpinned assignment projects only through an explicit
// flag, the legacy opt-in for reading what an older worker committed.
func selectedForInspection(job assignment, ext Extension, flagID string) (Extension, error) {
	if job.Version == 2 {
		if flagID != "" && flagID != job.Extension {
			return Extension{}, fmt.Errorf("extension mismatch: workdesk is pinned to %q, not %q", job.Extension, flagID)
		}
		return requireRegistered(job.Extension, ext)
	}
	return requireRegistered(flagID, ext)
}

// projectTurn runs the extension projection for the submission the receipt
// reports. A projection failure fails the receipt: a partial view of committed
// state is worse than none.
func projectTurn(ctx context.Context, storage CommittedReader, ext Extension, record durable.SubmissionRecord, job assignment, result *Result) error {
	if ext.Project == nil {
		return nil
	}
	projection, err := ext.Project(ctx, CommittedTurn{Store: storage, RequestID: job.RequestID, Submission: record})
	if err != nil {
		return fmt.Errorf("project extension %q: %w", ext.ID, err)
	}
	result.Question = projection.Question
	// A resident worker's receipt reports the underlying submission status
	// because the worker stays alive for the answer; only a batch run's
	// terminal status is the projection's to relabel.
	if projection.Status != "" && !job.Resident {
		result.Status = projection.Status
	}
	if len(projection.Fields) > 0 {
		if result.fields == nil {
			result.fields = map[string]json.RawMessage{}
		}
		for key, value := range projection.Fields {
			result.fields[key] = value
		}
	}
	return nil
}

// canonicalResultKeys are the JSON field names a projection may not override.
func canonicalResultKeys() map[string]bool {
	keys := map[string]bool{}
	shape := reflect.TypeOf(Result{})
	for i := 0; i < shape.NumField(); i++ {
		name, _, _ := strings.Cut(shape.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

// MarshalJSON flattens the projection fields beside the canonical receipt.
// Canonical fields win every collision, so an extension can add but never
// rewrite what the host commits to.
func (r Result) MarshalJSON() ([]byte, error) {
	type canonical Result
	raw, err := json.Marshal(canonical(r))
	if err != nil || len(r.fields) == 0 {
		return raw, err
	}
	merged := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &merged); err != nil {
		return nil, err
	}
	canonicalKeys := canonicalResultKeys()
	for key, value := range r.fields {
		if canonicalKeys[key] {
			continue
		}
		merged[key] = value
	}
	return json.Marshal(merged)
}
