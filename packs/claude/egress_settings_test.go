package claude_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// managedSettingsFiles is every managed settings file of the pack by its name:
// the file of each dev profile, and the template rendered without hook rows. A
// template that templateSettings does not render fails the test, so that a
// later one cannot be missed.
func managedSettingsFiles(t *testing.T) map[string]map[string]any {
	t.Helper()
	template := "sandbox/" + settingsTemplate
	templates, err := filepath.Glob("sandbox/*.tmpl")
	if err != nil || !slices.Equal(templates, []string{template}) {
		t.Fatalf("the templates are %q, want only %s: %v", templates, template, err)
	}
	files := map[string]map[string]any{template: templateSettings(t)}

	names, err := filepath.Glob("sandbox/dev*/*/managed-settings.json")
	if err != nil || len(names) == 0 {
		t.Fatalf("no dev profile has a managed settings file: %v", err)
	}
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var values map[string]any
		if err := json.Unmarshal(raw, &values); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		files[name] = values
	}
	return files
}

// These keys keep the client's own web tools, tool servers and connectors off
// by default. They bind the client only. A program the lead runs is limited by
// the sandbox and its network policy, and that policy cannot tell apart the
// uses of a host it lets through.
func TestManagedSettingsDenyTheWeb(t *testing.T) {
	for name, values := range managedSettingsFiles(t) {
		t.Run(name, func(t *testing.T) {
			permissions, _ := values["permissions"].(map[string]any)
			deny, _ := permissions["deny"].([]any)
			for _, tool := range []string{"WebFetch", "WebSearch"} {
				if !slices.Contains(deny, any(tool)) {
					t.Errorf("permissions.deny is %v and lacks %s", deny, tool)
				}
			}
			// A missing list blocks no server, so it does not pass for an empty one.
			if servers, ok := values["allowedMcpServers"].([]any); !ok || len(servers) != 0 {
				t.Errorf("allowedMcpServers is %v, want a list that is present and empty", values["allowedMcpServers"])
			}
			for _, key := range []string{"allowManagedMcpServersOnly", "disableClaudeAiConnectors"} {
				if values[key] != true {
					t.Errorf("%s is %v, want true", key, values[key])
				}
			}
		})
	}
}
