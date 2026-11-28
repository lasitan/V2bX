package conf

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPersistAgentControlPlaneRemovesNodes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	src := `{
  "Log": {"Level": "info"},
  "Cores": [{"Type": "sing"}],
  "Agent": {"Mode": "auto", "Path": "/api/agent/ws"},
  "Nodes": [{
    "ApiHost": "https://panel.example.com",
    "ApiKey": "secret",
    "NodeID": 870,
    "NodeType": "vless",
    "ListenIP": "::",
    "VlessConfig": {"Network": "ws"}
  }]
}`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	err := PersistAgentControlPlane(path, AgentConfig{
		APIHost:   "https://panel.example.com",
		MachineID: 12,
		Token:     "agent-token",
		Path:      "/api/agent/ws",
		Core:      "sing",
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	if _, ok := root["Nodes"]; ok {
		t.Fatalf("Nodes should be removed, got %s", root["Nodes"])
	}
	var agent AgentConfig
	if err := json.Unmarshal(root["Agent"], &agent); err != nil {
		t.Fatal(err)
	}
	if agent.Mode != AgentModeGRPC {
		t.Fatalf("Mode=%q", agent.Mode)
	}
	if agent.MachineID != 12 || agent.Token != "agent-token" {
		t.Fatalf("%+v", agent)
	}
	if _, ok := root["Cores"]; !ok {
		t.Fatal("Cores should remain")
	}

	// idempotent
	if err := PersistAgentControlPlane(path, agent); err != nil {
		t.Fatal(err)
	}
}
