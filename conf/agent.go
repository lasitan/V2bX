package conf

import (
	"os"
	"strconv"
	"strings"
)

const (
	AgentModeAuto = "auto" // probe WSS once; on success lock to wss; else UniProxy HTTP
	AgentModeWSS  = "wss"  // Agent WSS only; never fall back to UniProxy HTTP
	AgentModeHTTP = "http" // force UniProxy
)

// AgentConfig controls Agent WSS v2 vs UniProxy HTTP.
//
// After a successful WSS auth, the running process persists Mode=wss and removes
// Nodes from the config file — panel-owned fields must not remain as local entries.
//
// Local config while on WSS should only keep Log / Cores / Agent credentials.
// Node listen/protocol/users/certs come from panel snapshot/pushes.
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

// NormalizeAgent fills Agent fields from Nodes/Cores/env for first-time upgrade.
// Nodes are only a bootstrap source; once Mode=wss is persisted they are removed.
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
	// Bootstrap only: candidate machine id from first NodeID when upgrading old configs.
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

// AgentLocalOptions returns machine-local Options that are NOT panel-owned.
// Protocol / users / cert material must come from the panel over WSS.
func (p *Conf) AgentLocalOptions() Options {
	return Options{
		ListenIP:   "0.0.0.0",
		SendIP:     "0.0.0.0",
		Core:       p.AgentConfig.Core,
		CoreName:   p.AgentConfig.CoreName,
		CertConfig: NewCertConfig(),
	}
}

// DefaultNodeOptions returns a template Options from the first legacy node, or safe defaults.
// Used only by UniProxy HTTP path.
func (p *Conf) DefaultNodeOptions() Options {
	if len(p.NodeConfig) > 0 {
		return p.NodeConfig[0].Options
	}
	return p.AgentLocalOptions()
}
