package workbench

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentManagementOperationsExposeRealDynamicPaths(t *testing.T) {
	ops := map[string]AgentOperation{}
	for _, op := range AgentOperations() {
		if _, exists := ops[op.Name]; exists {
			t.Fatalf("duplicate operation %s", op.Name)
		}
		ops[op.Name] = op
	}
	for _, tc := range []struct {
		name   string
		input  string
		path   string
		fields []string
	}{
		{"guest.exec", `{"command":"dpkg -l"}`, "/api/guest/exec", []string{"command", "cwd", "env", "timeout_seconds", "max_output_bytes"}},
		{"terminals.close", `{"id":"0011223344556677"}`, "/api/terminals/0011223344556677", []string{"id"}},
		{"desktop-apps.get", `{"plugin":"workshop","app":"draw"}`, "/api/desktop-apps/workshop/draw/status", []string{"plugin", "app"}},
		{"desktop-apps.stop", `{"plugin":"workshop","app":"draw"}`, "/api/desktop-apps/workshop/draw/stop", []string{"plugin", "app"}},
		{"claude-desktop.stop", `{}`, "/api/claude-desktop/stop", nil},
		{"desktop-instances.resize", `{"id":"default","width":1200,"height":800}`, "/api/desktop-instances/default/resize", []string{"id", "width", "height", "scale"}},
	} {
		op, ok := ops[tc.name]
		if !ok {
			t.Fatalf("%s missing", tc.name)
		}
		path, err := op.endpoint(json.RawMessage(tc.input))
		if err != nil || path != tc.path {
			t.Errorf("%s path = %q, %v", tc.name, path, err)
		}
		properties := op.InputSchema["properties"].(map[string]any)
		for _, field := range tc.fields {
			if _, ok := properties[field]; !ok {
				t.Errorf("%s schema missing %s: %v", tc.name, field, properties)
			}
		}
	}
	for _, input := range []string{
		`{"plugin":"../x","app":"draw"}`,
		`{"plugin":"workshop","app":"a/b"}`,
		`{"plugin":"","app":"draw"}`,
	} {
		if _, err := ops["desktop-apps.start"].endpoint(json.RawMessage(input)); err == nil {
			t.Errorf("accepted unsafe path input %s", input)
		}
	}
	guestProperties := ops["guest.exec"].InputSchema["properties"].(map[string]any)
	if guestProperties["env"].(map[string]any)["type"] != "object" {
		t.Fatalf("guest exec env schema = %v", guestProperties["env"])
	}
}

func TestAgentGuestExecSchemaDescribesFullCommandSurface(t *testing.T) {
	var operation AgentOperation
	for _, op := range AgentOperations() {
		if op.Name == "guest.exec" {
			operation = op
		}
	}
	if operation.Name == "" || !strings.Contains(operation.Description, "apt") || !strings.Contains(operation.Description, "systemctl") {
		t.Fatalf("guest exec missing or white-listed: %+v", operation)
	}
	raw, _ := json.Marshal(operation.InputSchema)
	if !strings.Contains(string(raw), `"timeout_seconds"`) || !strings.Contains(string(raw), `"max_output_bytes"`) {
		t.Fatalf("schema = %s", raw)
	}
}
