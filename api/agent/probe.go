package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type ProbeResult struct {
	OK        bool
	MachineID int
	Reason    string
}

// ProbeAuth dials Agent WSS and performs one auth round-trip.
// timeout should be short (e.g. 5s) for startup detection.
func ProbeAuth(ctx context.Context, cfg ClientConfig, timeout time.Duration) ProbeResult {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if cfg.Path == "" {
		cfg.Path = "/api/agent/ws"
	}
	if strings.TrimSpace(cfg.APIHost) == "" || cfg.MachineID <= 0 || strings.TrimSpace(cfg.Token) == "" {
		return ProbeResult{Reason: "missing api_host/machine_id/token"}
	}

	wsURL, err := buildWSURL(cfg.APIHost, cfg.Path)
	if err != nil {
		return ProbeResult{Reason: err.Error()}
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: timeout,
		Proxy:            http.ProxyFromEnvironment,
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, _, err := dialer.DialContext(probeCtx, wsURL, nil)
	if err != nil {
		return ProbeResult{Reason: "dial: " + err.Error()}
	}
	defer conn.Close()

	authFrame, err := newFrame(TypeAuth, "probe-auth", AuthPayload{
		MachineID: cfg.MachineID,
		Token:     cfg.Token,
	})
	if err != nil {
		return ProbeResult{Reason: err.Error()}
	}
	raw, _ := json.Marshal(authFrame)
	_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		return ProbeResult{Reason: "write auth: " + err.Error()}
	}

	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return ProbeResult{Reason: "read: " + err.Error()}
		}
		if msgType != websocket.TextMessage {
			continue
		}
		frame, err := decodeFrame(data)
		if err != nil {
			continue
		}
		switch frame.Type {
		case TypeAuthOK:
			return ProbeResult{OK: true, MachineID: cfg.MachineID, Reason: "auth_ok"}
		case TypeAuthFail:
			var p AuthFailPayload
			_ = frame.DecodePayload(&p)
			msg := p.Error
			if p.Message != "" {
				msg = p.Error + ": " + p.Message
			}
			return ProbeResult{Reason: "auth_fail: " + msg}
		default:
			// ignore unrelated frames before auth completes
		}
	}
}

func buildWSURL(apiHost, path string) (string, error) {
	host := strings.TrimSpace(apiHost)
	if host == "" {
		return "", fmt.Errorf("empty API host")
	}
	u, err := url.Parse(host)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}
	if path == "" {
		path = "/api/agent/ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
