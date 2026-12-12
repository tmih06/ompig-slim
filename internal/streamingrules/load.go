package streamingrules

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed builtin/*.md
var builtins embed.FS

type settings struct {
	enabled  bool
	builtin  bool
	disabled map[string]bool
}

func readSettings(values map[string]any) settings {
	result := settings{enabled: true, builtin: true, disabled: map[string]bool{}}
	values, _ = values["ttsr"].(map[string]any)
	if enabled, ok := values["enabled"].(bool); ok {
		result.enabled = enabled
	}
	if builtin, ok := values["builtinRules"].(bool); ok {
		result.builtin = builtin
	}
	if names, ok := values["disabledRules"].([]any); ok {
		for _, name := range names {
			if name, ok := name.(string); ok {
				result.disabled[name] = true
			}
		}
	}
	return result
}

type builtinCatalog struct {
	rules    []*rule
	warnings []string
}

func loadBuiltinCatalog() builtinCatalog {
	var catalog builtinCatalog
	files, err := fs.Glob(builtins, "builtin/*.md")
	if err != nil {
		catalog.warnings = append(catalog.warnings, "cannot list built-in rules: "+err.Error())
		return catalog
	}
	for _, file := range files {
		data, err := builtins.ReadFile(file)
		if err != nil {
			catalog.warnings = append(catalog.warnings, "cannot read "+file+": "+err.Error())
			continue
		}
		name := strings.TrimSuffix(filepath.Base(file), ".md")
		r, _, err := parseRule(name, file, string(data), true)
		if err != nil {
			catalog.warnings = append(catalog.warnings, fmt.Sprintf("%s: %s", file, err))
			continue
		}
		if r != nil {
			catalog.rules = append(catalog.rules, r)
		}
	}
	return catalog
}

func loadRules(cwd, agentDir string, config settings) ([]*rule, []string) {
	return loadRulesWithCatalog(cwd, agentDir, config, loadBuiltinCatalog())
}

func loadRulesWithCatalog(cwd, agentDir string, config settings, catalog builtinCatalog) ([]*rule, []string) {
	if !config.enabled {
		return nil, nil
	}
	var rules []*rule
	var warnings []string
	seen := map[string]bool{}
	add := func(name, file string, data []byte, builtin bool) {
		if seen[name] || config.disabled[name] {
			return
		}
		r, disabled, err := parseRule(name, file, string(data), builtin)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %s", file, err))
			return
		}
		if disabled || r != nil {
			seen[name] = true
		}
		if r != nil {
			rules = append(rules, r)
		}
	}
	var directories []string
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		for _, configDir := range []string{".pi", ".agents", ".omp", ".cursor"} {
			directories = append(directories, filepath.Join(dir, configDir, "rules"))
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil || filepath.Dir(dir) == dir {
			break
		}
	}
	directories = append(directories, filepath.Join(agentDir, "rules"))
	for _, directory := range directories {
		entries, err := os.ReadDir(directory)
		if err != nil {
			if !os.IsNotExist(err) {
				warnings = append(warnings, "cannot read "+directory+": "+err.Error())
			}
			continue
		}
		for _, entry := range entries {
			ext := filepath.Ext(entry.Name())
			if entry.IsDir() || (ext != ".md" && ext != ".mdc") {
				continue
			}
			file := filepath.Join(directory, entry.Name())
			data, err := os.ReadFile(file)
			if err != nil {
				warnings = append(warnings, "cannot read "+file+": "+err.Error())
				continue
			}
			add(strings.TrimSuffix(entry.Name(), ext), file, data, false)
		}
	}
	if config.builtin {
		warnings = append(warnings, catalog.warnings...)
		for _, r := range catalog.rules {
			if seen[r.name] || config.disabled[r.name] {
				continue
			}
			seen[r.name] = true
			rules = append(rules, r)
		}
	}
	return rules, warnings
}
