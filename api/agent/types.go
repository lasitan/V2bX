package agent

import "encoding/json"

// Downlink types (panel -> node)
const (
	TypeAuthOK           = "auth_ok"
	TypeAuthFail         = "auth_fail"
	TypeSnapshot         = "snapshot"
	TypeConfigPush       = "config_push"
	TypeNodeConfigPush   = "node_config_push"
	TypeUsersPush        = "users_push"
	TypeNodeSetEnabled   = "node_set_enabled"
	TypeNodeReload       = "node_reload"
	TypeNodeRestart      = "node_restart"
	TypeCertPush         = "cert_push"
	TypeDNSPush          = "dns_push"
	TypeDNSOverride      = "dns_override"
	TypeCommand          = "command"
	TypePolicy           = "policy"
	TypeUserKick         = "user_kick"
	TypeUserBan          = "user_ban"
	TypeUserLimits       = "user_limits"
	TypeMachineMode      = "machine_mode"
	TypeLogLevel         = "log_level"
	TypeLogSubscribe     = "log_subscribe"
	TypeLogUnsubscribe   = "log_unsubscribe"
	TypeQueryMetrics     = "query_metrics"
	TypeQueryStatus      = "query_status"
	TypePing             = "ping"
)

// Uplink types (node -> panel)
const (
	TypeAuth           = "auth"
	TypeAck            = "ack"
	TypeNack           = "nack"
	TypeAlive          = "alive"
	TypeTraffic        = "traffic"
	TypeUserOnline     = "user_online"
	TypeUserAlive      = "user_alive"
	TypePong           = "pong"
	TypeLogLine        = "log_line"
	TypeMetricsReport  = "metrics_report"
	TypeStatusReport   = "status_report"
	TypeAlert          = "alert"
)

// Error codes
const (
	ErrStaleRevision = "STALE_REVISION"
	ErrUnauthorized  = "UNAUTHORIZED"
	ErrApplyFailed   = "APPLY_FAILED"
	ErrUnknownType   = "UNKNOWN_TYPE"
)

type AuthPayload struct {
	MachineID int    `json:"machine_id"`
	Token     string `json:"token"`
}

type AuthOKPayload struct {
	MachineID  int   `json:"machine_id"`
	ServerTime int64 `json:"server_time"`
}

type AuthFailPayload struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type RevisionPayload struct {
	ConfigRevision int64 `json:"config_revision"`
	BaseRevision   int64 `json:"base_revision,omitempty"`
}

type SnapshotPayload struct {
	ConfigRevision int64            `json:"config_revision"`
	Machine        MachineState     `json:"machine"`
	BaseConfig     BaseConfig       `json:"base_config"`
	Nodes          []NodeSnapshot   `json:"nodes"`
	Certificates   []json.RawMessage `json:"certificates"`
	DNS            json.RawMessage  `json:"dns"`
	DNSOverride    json.RawMessage  `json:"dns_override"`
}

type MachineState struct {
	Mode     string `json:"mode"`
	LogLevel string `json:"log_level"`
}

type BaseConfig struct {
	PushInterval int `json:"push_interval"`
	PullInterval int `json:"pull_interval"`
}

type NodeSnapshot struct {
	ID            int             `json:"id"`
	DBID          int             `json:"db_id"`
	Type          string          `json:"type"`
	Name          string          `json:"name"`
	Enabled       bool            `json:"enabled"`
	Config        json.RawMessage `json:"config"`
	Users         []UserInfo      `json:"users"`
	CertificateID int             `json:"certificate_id"`
}

type UserInfo struct {
	ID          int    `json:"id"`
	UUID        string `json:"uuid"`
	SpeedLimit  int    `json:"speed_limit"`
	DeviceLimit int    `json:"device_limit"`
}

type ConfigPushPayload struct {
	ConfigRevision int64          `json:"config_revision"`
	BaseRevision   int64          `json:"base_revision"`
	Nodes          []NodeSnapshot `json:"nodes"`
}

type UsersPushPayload struct {
	ConfigRevision int64            `json:"config_revision"`
	BaseRevision   int64            `json:"base_revision"`
	Nodes          []UsersPushNode  `json:"nodes"`
}

type UsersPushNode struct {
	ID     int       `json:"id"`
	Upsert []UserInfo `json:"upsert"`
	Remove []int     `json:"remove"`
}

type NodeSetEnabledPayload struct {
	ConfigRevision int64               `json:"config_revision"`
	BaseRevision   int64               `json:"base_revision"`
	Nodes          []NodeEnabledItem   `json:"nodes"`
}

type NodeEnabledItem struct {
	ID      int  `json:"id"`
	Enabled bool `json:"enabled"`
}

type NodeIDsPayload struct {
	ConfigRevision int64 `json:"config_revision"`
	BaseRevision   int64 `json:"base_revision"`
	NodeIDs        []int `json:"node_ids"`
}

type CommandPayload struct {
	ConfigRevision  int64  `json:"config_revision"`
	BaseRevision    int64  `json:"base_revision"`
	Action          string `json:"action"`
	Reason          string `json:"reason"`
	CertificateIDs  []int  `json:"certificate_ids"`
}

type PolicyPayload struct {
	ConfigRevision int64 `json:"config_revision"`
	BaseRevision   int64 `json:"base_revision"`
	FullRestart    struct {
		MinUptimeSec int  `json:"min_uptime_sec"`
		RequireIdle  bool `json:"require_idle"`
	} `json:"full_restart"`
}

type MachineModePayload struct {
	ConfigRevision int64  `json:"config_revision"`
	BaseRevision   int64  `json:"base_revision"`
	Mode           string `json:"mode"`
}

type LogLevelPayload struct {
	ConfigRevision int64  `json:"config_revision"`
	BaseRevision   int64  `json:"base_revision"`
	Level          string `json:"level"`
}

type UserKickPayload struct {
	UserIDs []int `json:"user_ids"`
	NodeIDs []int `json:"node_ids"`
}

type UserBanPayload struct {
	Users []struct {
		ID     int  `json:"id"`
		Banned bool `json:"banned"`
	} `json:"users"`
}

type UserLimitsPayload struct {
	Users []struct {
		ID          int `json:"id"`
		SpeedLimit  int `json:"speed_limit"`
		DeviceLimit int `json:"device_limit"`
	} `json:"users"`
	NodeIDs []int `json:"node_ids"`
}

type AckPayload struct {
	ConfigRevision int64 `json:"config_revision,omitempty"`
}

type NackPayload struct {
	Error            string `json:"error"`
	Message          string `json:"message,omitempty"`
	AppliedRevision  int64  `json:"applied_revision,omitempty"`
}

type TrafficPayload map[string]map[string][]int64 // node_id -> uid -> [up, down]

type AlivePayload map[string]map[string][]string // node_id -> uid -> ips

type StatusReportPayload struct {
	UptimeSec       int64  `json:"uptime_sec"`
	AgentVersion    string `json:"agent_version"`
	Kernel          KernelStatus `json:"kernel"`
	Process         ProcessStatus `json:"process"`
	Mode            string `json:"mode"`
	AppliedRevision int64  `json:"applied_revision"`
}

type KernelStatus struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Running bool   `json:"running"`
}

type ProcessStatus struct {
	PID int `json:"pid"`
	FDs int `json:"fds"`
}

type AlertPayload struct {
	Severity string         `json:"severity"`
	Code     string         `json:"code"`
	Message  string         `json:"message"`
	Data     map[string]any `json:"data"`
}

func IsConfigType(typ string) bool {
	switch typ {
	case TypeSnapshot, TypeConfigPush, TypeNodeConfigPush, TypeUsersPush,
		TypeNodeSetEnabled, TypeNodeReload, TypeNodeRestart,
		TypeCertPush, TypeDNSPush, TypeDNSOverride,
		TypeCommand, TypePolicy, TypeMachineMode, TypeLogLevel:
		return true
	default:
		return false
	}
}
