package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"

	"github.com/MichaelKinsy/PiG/agent"
)

// fileRevisionGuard tracks the exact bytes read by each session and refuses
// edit/write mutations of a different revision. The check for edit/write runs
// inside the file mutation queue, so mutations coordinated by the tools cannot
// interpose between the comparison and the write. Mutations outside the tool
// pipeline (for example shell commands) invalidate the recorded revision and
// require a fresh read instead of being silently overwritten. Entries are
// bounded; evicting one is safe because it only requires the session to read
// that file again.
const maxTrackedFileRevisions = 4096

var fileRevisionGuard = struct {
	sync.Mutex
	revisions map[fileRevisionKey][sha256.Size]byte
	order     [maxTrackedFileRevisions]fileRevisionKey
	count     int
	next      int
}{revisions: make(map[fileRevisionKey][sha256.Size]byte)}

type fileRevisionKey struct {
	session string
	path    string
}

func revisionKeyFor(ctx context.Context, path string) fileRevisionKey {
	env, _ := agent.ToolEnvironmentFrom(ctx)
	key, err := canonicalKey(path)
	if err != nil {
		key = path
	}
	return fileRevisionKey{session: env.SessionID, path: key}
}

func rememberFileRevision(ctx context.Context, path string, revision [sha256.Size]byte) {
	key := revisionKeyFor(ctx, path)
	if key.session == "" {
		// A direct tool invocation has no session boundary to enforce. Agent-run
		// tools always carry ToolEnvironment.SessionID.
		return
	}
	fileRevisionGuard.Lock()
	if _, exists := fileRevisionGuard.revisions[key]; !exists {
		if fileRevisionGuard.count == maxTrackedFileRevisions {
			delete(fileRevisionGuard.revisions, fileRevisionGuard.order[fileRevisionGuard.next])
		} else {
			fileRevisionGuard.count++
		}
		fileRevisionGuard.order[fileRevisionGuard.next] = key
		fileRevisionGuard.next = (fileRevisionGuard.next + 1) % maxTrackedFileRevisions
	}
	fileRevisionGuard.revisions[key] = revision
	fileRevisionGuard.Unlock()
}

type fileRevisionComparison int

const (
	fileRevisionUnread fileRevisionComparison = iota
	fileRevisionFresh
	fileRevisionStale
)

func compareFileRevision(ctx context.Context, path string, contents []byte) fileRevisionComparison {
	key := revisionKeyFor(ctx, path)
	if key.session == "" {
		return fileRevisionFresh
	}
	fileRevisionGuard.Lock()
	expected, ok := fileRevisionGuard.revisions[key]
	fileRevisionGuard.Unlock()
	if !ok {
		return fileRevisionUnread
	}
	if expected != sha256.Sum256(contents) {
		return fileRevisionStale
	}
	return fileRevisionFresh
}

func fileRevisionError(toolName, displayPath string, comparison fileRevisionComparison) string {
	if comparison == fileRevisionUnread {
		return fmt.Sprintf("Cannot %s %s: the existing file has not been read in this session. Read it first so existing work is not overwritten.", toolName, displayPath)
	}
	return fmt.Sprintf("Cannot %s %s: the file changed since it was last read in this session. Read it again before overwriting existing work.", toolName, displayPath)
}
