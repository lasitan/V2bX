package conf

import (
	"os"
	"strconv"
	"strings"
)

const (
	AgentModeAuto = "auto" // probe WSS, fallback UniProxy
	AgentModeWSS  = "wss"  // force WSS (still fallback if probe fails)
	AgentModeHTTP = "http" // force UniProxy
)

// AgentConfig controls Agent WSS v2 vs UniProxy HTTP.
//
// Seamless upgrade:
//   - Omit Agent → Mode=auto, inherit Nodes, probe WSS at startup.
//   - Mode=http → never use WSS.
//   - Mode=wss or Enabled=true → prefer WSS.
//   - ApiHost/Token/Core inherited from Nodes when empty.
//   - MachineID may come from config, env V2BX_MACHINE_ID, or first NodeID candidate.
type AgentConfig struct {
	Enabled   bool   `json:"Enabled"`
	Mode      string `json:"Mode"` // auto | wss | http
	APIHost   string `json:"ApiHost"`
	MachineID int    `json:"MachineID"`
	Token     string `json:"Token"`
	Path      string `json:"Path"`
	Core      string `json:"Core"`
	CoreName  string `json:"CoreName"`

	// ProbeTimeoutSec is used by auto-detect (default 5).
	ProbeTimeoutSec int `json:"ProbeTimeoutSec"`
}

// ResolvedMode returns normalized mode.
func (a AgentConfig) ResolvedMode() string {
	m := strings.ToLower(strings.TrimSpace(a.Mode))
	switch m {
	case AgentModeWSS, AgentModeHTTP, AgentModeAuto:
		return m
	default:
		if a.Enabled {
			return AgentModeWSS
		}
		return AgentModeAuto
	}
}

// HasProbeCredentials reports whether an auth probe can be attempted.
func (a AgentConfig) HasProbeCredentials() bool {
	return strings.TrimSpace(a.APIHost) != "" && a.MachineID > 0 && strings.TrimSpace(a.Token) != ""
}

// NormalizeAgent fills Agent fields from Nodes/Cores/env for seamless upgrades.
func (p *Conf) NormalizeAgent() {
	a := &p.AgentConfig
	if a.Path == "" {
		a.Path = "/api/agent/ws"
	}
	if a.ProbeTimeoutSec <= 0 {
		a.ProbeTimeoutSec = 5
	}

	var first *NodeConfig
	if len(p.NodeConfig) > 0 {
		first = &p.NodeConfig[0]
	}

	if a.APIHost == "" && first != nil {
		a.APIHost = strings.TrimSpace(first.ApiConfig.APIHost)
	}
	if a.Token == "" && first != nil {
		a.Token = strings.TrimSpace(first.ApiConfig.Key)
	}
	if a.Core == "" && first != nil {
		a.Core = strings.TrimSpace(first.Options.Core)
		if a.CoreName == "" {
			a.CoreName = strings.TrimSpace(first.Options.CoreName)
		}
	}
	if a.Core == "" && len(p.CoresConfig) > 0 {
		a.Core = strings.TrimSpace(p.CoresConfig[0].Type)
		if a.CoreName == "" {
			a.CoreName = strings.TrimSpace(p.CoresConfig[0].Name)
		}
	}
	if a.Core == "" {
		a.Core = "sing"
	}

	if a.MachineID <= 0 {
		if v := strings.TrimSpace(os.Getenv("V2BX_MACHINE_ID")); v != "" {
			if id, err := strconv.Atoi(v); err == nil && id > 0 {
				a.MachineID = id
			}
		}
	}
	if a.Token == "" {
		if v := strings.TrimSpace(os.Getenv("V2BX_AGENT_TOKEN")); v != "" {
			a.Token = v
		}
	}
	// Migration candidate: many panels map one machine to one node.
	if a.MachineID <= 0 && first != nil && first.ApiConfig.NodeID > 0 {
		a.MachineID = first.ApiConfig.NodeID
	}

	if strings.TrimSpace(a.Mode) == "" {
		if a.Enabled {
			a.Mode = AgentModeWSS
		} else {
			a.Mode = AgentModeAuto
		}
	}
}

// MachineIDCandidates returns IDs to try during WSS auth probe.
func (p *Conf) MachineIDCandidates() []int {
	seen := map[int]struct{}{}
	var out []int
	add := func(id int) {
		if id <= 0 {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	add(p.AgentConfig.MachineID)
	for i := range p.NodeConfig {
		add(p.NodeConfig[i].ApiConfig.NodeID)
	}
	return out
}

// LegacyNodeOptions maps old Nodes[].NodeID → Options for Agent apply (cert/listen/limits).
func (p *Conf) LegacyNodeOptions() map[int]Options {
	out := make(map[int]Options, len(p.NodeConfig))
	for i := range p.NodeConfig {
		n := p.NodeConfig[i]
		if n.ApiConfig.NodeID <= 0 {
			continue
		}
		out[n.ApiConfig.NodeID] = n.Options
	}
	return out
}

// DefaultNodeOptions returns a template Options from the first legacy node, or safe defaults.
func (p *Conf) DefaultNodeOptions() Options {
	if len(p.NodeConfig) > 0 {
		return p.NodeConfig[0].Options
	}
	return Options{
		ListenIP:   "0.0.0.0",
		SendIP:     "0.0.0.0",
		Core:       p.AgentConfig.Core,
		CoreName:   p.AgentConfig.CoreName,
		CertConfig: NewCertConfig(),
	}
}
