package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/InazumaV/V2bX/api/panel"
)

// ToPanelNode converts a snapshot node into the existing panel.NodeInfo model.
// Config JSON is expected to match UniProxy /config response shapes.
func (n NodeSnapshot) ToPanelNode(pushInterval, pullInterval int) (*panel.NodeInfo, error) {
	nodeType := strings.ToLower(n.Type)
	switch nodeType {
	case "v2ray":
		nodeType = "vmess"
	}
	info := &panel.NodeInfo{
		Id:   n.ID,
		Type: nodeType,
		RawDNS: panel.RawDNS{
			DNSMap:  make(map[string]map[string]interface{}),
			DNSJson: []byte(""),
		},
	}
	if pushInterval > 0 {
		info.PushInterval = time.Duration(pushInterval) * time.Second
	} else {
		info.PushInterval = 60 * time.Second
	}
	if pullInterval > 0 {
		info.PullInterval = time.Duration(pullInterval) * time.Second
	} else {
		info.PullInterval = 60 * time.Second
	}

	cfg := n.Config
	if len(cfg) == 0 {
		cfg = []byte("{}")
	}

	var cm *panel.CommonNode
	switch nodeType {
	case "vmess", "vless":
		rsp := &panel.VAllssNode{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode %s config: %w", nodeType, err)
		}
		if len(rsp.NetworkSettingsBack) > 0 {
			rsp.NetworkSettings = rsp.NetworkSettingsBack
			rsp.NetworkSettingsBack = nil
		}
		if rsp.TlsSettingsBack != nil {
			rsp.TlsSettings = *rsp.TlsSettingsBack
			rsp.TlsSettingsBack = nil
		}
		cm = &rsp.CommonNode
		info.VAllss = rsp
		info.Security = rsp.Tls
	case "shadowsocks":
		rsp := &panel.ShadowsocksNode{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode shadowsocks config: %w", err)
		}
		cm = &rsp.CommonNode
		info.Shadowsocks = rsp
		info.Security = panel.None
	case "trojan":
		rsp := &panel.TrojanNode{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode trojan config: %w", err)
		}
		cm = &rsp.CommonNode
		info.Trojan = rsp
		info.Security = panel.Tls
	case "tuic":
		rsp := &panel.TuicNode{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode tuic config: %w", err)
		}
		cm = &rsp.CommonNode
		info.Tuic = rsp
		info.Security = panel.Tls
	case "anytls":
		rsp := &panel.AnyTlsNode{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode anytls config: %w", err)
		}
		cm = &rsp.CommonNode
		info.AnyTls = rsp
		info.Security = panel.Tls
	case "hysteria":
		rsp := &panel.HysteriaNode{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode hysteria config: %w", err)
		}
		cm = &rsp.CommonNode
		info.Hysteria = rsp
		info.Security = panel.Tls
	case "hysteria2":
		rsp := &panel.Hysteria2Node{}
		if err := json.Unmarshal(cfg, rsp); err != nil {
			return nil, fmt.Errorf("decode hysteria2 config: %w", err)
		}
		cm = &rsp.CommonNode
		info.Hysteria2 = rsp
		info.Security = panel.Tls
	default:
		return nil, fmt.Errorf("unsupported node type: %s", nodeType)
	}
	if cm == nil {
		cm = &panel.CommonNode{}
	}
	if cm.BaseConfig != nil {
		if cm.BaseConfig.PushInterval != nil {
			info.PushInterval = panelInterval(cm.BaseConfig.PushInterval)
		}
		if cm.BaseConfig.PullInterval != nil {
			info.PullInterval = panelInterval(cm.BaseConfig.PullInterval)
		}
	}
	info.Common = cm
	cm.Routes = nil
	cm.BaseConfig = nil
	return info, nil
}

func panelInterval(v any) time.Duration {
	switch t := v.(type) {
	case int:
		return time.Duration(t) * time.Second
	case float64:
		return time.Duration(t) * time.Second
	case string:
		var n int
		_, _ = fmt.Sscanf(t, "%d", &n)
		return time.Duration(n) * time.Second
	default:
		return 60 * time.Second
	}
}

func (u UserInfo) ToPanel() panel.UserInfo {
	return panel.UserInfo{
		Id:          u.ID,
		Uuid:        u.UUID,
		SpeedLimit:  u.SpeedLimit,
		DeviceLimit: u.DeviceLimit,
	}
}

func UsersToPanel(users []UserInfo) []panel.UserInfo {
	out := make([]panel.UserInfo, 0, len(users))
	for _, u := range users {
		out = append(out, u.ToPanel())
	}
	return out
}
