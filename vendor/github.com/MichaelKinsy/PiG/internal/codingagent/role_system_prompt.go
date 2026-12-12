package codingagent

import (
	"os"
	"strings"

	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

// RoleSystemPrompt resolves a role's authored prompt binding. An existing path
// supplies the prompt text; any other nonempty value is literal prompt text.
// Relative paths follow the session cwd, matching Pi's other prompt inputs.
func RoleSystemPrompt(config modelroles.Config, role, cwd string) (string, bool) {
	input := strings.TrimSpace(config.ModelTags[role].SystemPrompt)
	if input == "" {
		return "", false
	}
	if path, err := ResolvePath(ExpandTildePath(input), cwd); err == nil {
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			if data, readErr := os.ReadFile(path); readErr == nil {
				return strings.TrimPrefix(string(data), "\ufeff"), true
			}
		}
	}
	return input, true
}
