package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"ompig-slim/internal/privatefs"
	"os"
	"path/filepath"
	"sync"
)

// rosterCacheName is the file in the agent directory that keeps each
// harness's last discovered roster, so startup never waits on a harness.
const rosterCacheName = "acp-models.json"

// rosterCache persists rosters by harness id. mu serializes the
// read-modify-write of concurrent discoveries in this process.
type rosterCache struct {
	path string
	mu   sync.Mutex
}

func (c *rosterCache) load() map[string]roster {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.read()
}

func (c *rosterCache) read() map[string]roster {
	rosters := map[string]roster{}
	if c.path == "" {
		return rosters
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return rosters
	}
	if json.Unmarshal(data, &rosters) != nil {
		// A corrupt cache is rediscovered rather than trusted.
		return map[string]roster{}
	}
	return rosters
}

// store replaces one harness's roster, keeping the others. The write is
// atomic: a crash leaves either the old or the new file.
func (c *rosterCache) store(id string, found roster) error {
	if c.path == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rosters := c.read()
	rosters[id] = found
	data, err := json.MarshalIndent(rosters, "", "  ")
	if err != nil {
		return fmt.Errorf("acp: encode roster cache: %w", err)
	}
	dir := filepath.Dir(c.path)
	if err := privatefs.EnsurePrivateDir(dir); err != nil {
		return fmt.Errorf("acp: roster cache directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".acp-models-*.json")
	if err != nil {
		return fmt.Errorf("acp: roster cache: %w", err)
	}
	cleanup := func(cause error) error {
		closeErr := temp.Close()
		if errors.Is(closeErr, fs.ErrClosed) {
			closeErr = nil
		}
		return errors.Join(cause, closeErr, os.Remove(temp.Name()))
	}
	if err := privatefs.RestrictFile(temp); err != nil {
		return cleanup(fmt.Errorf("acp: roster cache permissions: %w", err))
	}
	if _, err := temp.Write(data); err != nil {
		return cleanup(fmt.Errorf("acp: write roster cache: %w", err))
	}
	if err := temp.Close(); err != nil {
		return cleanup(fmt.Errorf("acp: write roster cache: %w", err))
	}
	if err := os.Rename(temp.Name(), c.path); err != nil {
		return errors.Join(fmt.Errorf("acp: replace roster cache: %w", err), os.Remove(temp.Name()))
	}
	if err := privatefs.SyncDir(dir); err != nil {
		return fmt.Errorf("acp: sync roster cache: %w", err)
	}
	return nil
}
