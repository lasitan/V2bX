package conf

import (
	"encoding/json"
	"testing"
)

func TestNormalizeAgentInheritsFromNodes(t *testing.T) {
	raw := []byte(`{
		"Cores":[{"Type":"sing"}],
		"Nodes":[{
			"ApiHost":"https://panel.example.com",
			"ApiKey":"secret-key",
			"NodeID":7,
			"NodeType":"vless",
			"Core":"sing",
			"ListenIP":"0.0.0.0"
		}],
		"Agent":{"Mode":"wss","MachineID":12}
	}`)
	c := New()
	if err := json.Unmarshal(raw, c); err != nil {
		t.Fatal(err)
	}
	c.NormalizeAgent()
	if c.AgentConfig.APIHost != "https://panel.example.com" {
		t.Fatalf("ApiHost=%q", c.AgentConfig.APIHost)
	}
	if c.AgentConfig.Token != "secret-key" {
		t.Fatalf("Token=%q", c.AgentConfig.Token)
	}
	if c.AgentConfig.Core != "sing" {
		t.Fatalf("Core=%q", c.AgentConfig.Core)
	}
	if c.AgentConfig.Path != "/api/agent/ws" {
		t.Fatalf("Path=%q", c.AgentConfig.Path)
	}
	if c.AgentConfig.ResolvedMode() != AgentModeGRPC {
		t.Fatalf("mode=%q", c.AgentConfig.ResolvedMode())
	}
	if c.AgentConfig.GrpcPort != 50051 {
		t.Fatalf("GrpcPort=%d", c.AgentConfig.GrpcPort)
	}
}

func TestMissingAgentDefaultsAuto(t *testing.T) {
	raw := []byte(`{
		"Cores":[{"Type":"sing"}],
		"Nodes":[{"ApiHost":"http://127.0.0.1","ApiKey":"k","NodeID":1,"NodeType":"vmess","Core":"sing"}]
	}`)
	c := New()
	if err := json.Unmarshal(raw, c); err != nil {
		t.Fatal(err)
	}
	c.NormalizeAgent()
	if c.AgentConfig.ResolvedMode() != AgentModeAuto {
		t.Fatalf("mode=%q", c.AgentConfig.ResolvedMode())
	}
	if c.AgentConfig.MachineID != 1 {
		t.Fatalf("expected MachineID candidate from NodeID, got %d", c.AgentConfig.MachineID)
	}
}

func TestModeHTTP(t *testing.T) {
	raw := []byte(`{
		"Cores":[{"Type":"sing"}],
		"Nodes":[{"ApiHost":"https://a.com","ApiKey":"k","NodeID":1,"NodeType":"vmess","Core":"sing"}],
		"Agent":{"Mode":"http","MachineID":9}
	}`)
	c := New()
	_ = json.Unmarshal(raw, c)
	c.NormalizeAgent()
	if c.AgentConfig.ResolvedMode() != AgentModeHTTP {
		t.Fatal(c.AgentConfig.ResolvedMode())
	}
}

func TestMachineIDCandidates(t *testing.T) {
	c := New()
	c.AgentConfig.MachineID = 9
	c.NodeConfig = []NodeConfig{
		{ApiConfig: ApiConfig{NodeID: 9}},
		{ApiConfig: ApiConfig{NodeID: 3}},
	}
	ids := c.MachineIDCandidates()
	if len(ids) != 2 || ids[0] != 9 || ids[1] != 3 {
		t.Fatalf("%v", ids)
	}
}

func TestAgentLocalOptionsIgnoresNodes(t *testing.T) {
	c := New()
	c.AgentConfig.Core = "sing"
	c.NodeConfig = []NodeConfig{{
		Options: Options{
			ListenIP:   "127.0.0.1",
			CertConfig: &CertConfig{CertMode: "file", CertFile: "/tmp/a.cer"},
		},
	}}
	opts := c.AgentLocalOptions()
	if opts.ListenIP != "0.0.0.0" {
		t.Fatalf("ListenIP=%q", opts.ListenIP)
	}
	if opts.CertConfig == nil || opts.CertConfig.CertMode != "none" {
		t.Fatalf("CertConfig=%+v", opts.CertConfig)
	}
}
