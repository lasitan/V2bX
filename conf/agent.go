package conf

import (
	"os"
	"strconv"
	"strings"
)

const (
	AgentModeAuto = "auto" // probe gRPC once; on success lock to grpc
	AgentModeGRPC = "grpc" // Agent gRPC only; never fall back to UniProxy HTTP
	AgentModeWSS  = "wss"  // legacy alias → grpc
	AgentModeHTTP = "http" // legacy; refused — HTTP control plane removed
)

// AgentConfig controls Agent gRPC control plane.
//
// After a successful gRPC auth, the running process persists Mode=grpc and removes
// Nodes from the config file — panel-owned fields must not remain as local entries.
type AgentConfig struct {
	Enabled   bool   `json:"Enabled"`
	Mode      string `json:"Mode"` // auto | grpc | wss(legacy) | http(rejected)
	APIHost   string `json:"ApiHost"`
	MachineID int    `json:"MachineID"`
	Token     string `json:"Token"`
	Path      string `json:"Path"` // legacy
	GrpcPort  int    `json:"GrpcPort"`
	Insecure  bool   `json:"Insecure"`
	Core      string `json:"Core"`
	CoreName  string `json:"CoreName"`

	// ProbeTimeoutSec is used by auto-detect (default 5).
	ProbeTimeoutSec int `json:"ProbeTimeoutSec"`
}

// ResolvedMode returns normalized mode. wss→grpc; http is kept only so detect can refuse it.
func (a AgentConfig) ResolvedMode() string {
	m := strings.ToLower(strings.TrimSpace(a.Mode))
	switch m {
	case AgentModeGRPC, AgentModeWSS:
		return AgentModeGRPC
	case AgentModeHTTP:
		return AgentModeHTTP
	case AgentModeAuto:
		return AgentModeAuto
	default:
		if a.Enabled {
			return AgentModeGRPC
		}
		return AgentModeAuto
	}
}

// HasProbeCredentials reports whether an auth probe can be attempted.
func (a AgentConfig) HasProbeCredentials() bool {
	return strings.TrimSpace(a.APIHost) != "" && a.MachineID > 0 && strings.TrimSpace(a.Token) != ""
}

// NormalizeAgent fills Agent fields from Nodes/Cores/env for first-time upgrade.
func (p *Conf) NormalizeAgent() {
	a := &p.AgentConfig
	if a.Path == "" {
		a.Path = "/api/agent/ws"
	}
	if a.GrpcPort <= 0 {
		a.GrpcPort = 50051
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
	if a.MachineID <= 0 && first != nil && first.ApiConfig.NodeID > 0 {
		a.MachineID = first.ApiConfig.NodeID
	}

	if strings.TrimSpace(a.Mode) == "" {
		if a.Enabled {
			a.Mode = AgentModeGRPC
		} else {
			a.Mode = AgentModeAuto
		}
	}
	// normalize legacy wss → grpc
	if strings.EqualFold(strings.TrimSpace(a.Mode), AgentModeWSS) {
		a.Mode = AgentModeGRPC
	}
}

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

func (p *Conf) AgentLocalOptions() Options {
	return Options{
		ListenIP:   "0.0.0.0",
		SendIP:     "0.0.0.0",
		Core:       p.AgentConfig.Core,
		CoreName:   p.AgentConfig.CoreName,
		CertConfig: NewCertConfig(),
	}
}

func (p *Conf) DefaultNodeOptions() Options {
	if len(p.NodeConfig) > 0 {
		return p.NodeConfig[0].Options
	}
	return p.AgentLocalOptions()
}
