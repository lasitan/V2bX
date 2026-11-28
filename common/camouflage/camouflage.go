package camouflage

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Config mirrors panel network_settings.camouflage.
type Config struct {
	Type       string            `json:"type"` // off | string | file | proxy (empty => string default)
	StatusCode int               `json:"status_code"`
	Headers    map[string]string `json:"headers"`
	Content    string            `json:"content"`
	Path       string            `json:"path"`
	Root       string            `json:"root"`
	URL        string            `json:"url"`
}

const defaultHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width, initial-scale=1"/>
<title>Welcome</title>
<style>
body{margin:0;font-family:Georgia,serif;background:#f7f5f0;color:#222}
main{max-width:720px;margin:12vh auto;padding:0 1.5rem}
h1{font-size:2rem;font-weight:normal;letter-spacing:.02em}
p{line-height:1.6;color:#555}
footer{margin-top:3rem;font-size:.85rem;color:#999}
</style>
</head>
<body>
<main>
<h1>Welcome</h1>
<p>This site is under maintenance. Please check back later.</p>
<footer>&copy; 2024</footer>
</main>
</body>
</html>
`

var (
	proxyClient = &http.Client{Timeout: 10 * time.Second}
	fileCache   sync.Map
)

func Enabled(cfg *Config) bool {
	if cfg == nil {
		return true // default on with built-in page
	}
	t := strings.ToLower(strings.TrimSpace(cfg.Type))
	return t != "off" && t != "none" && t != "disabled"
}

func IsWebSocketUpgrade(header []byte) bool {
	s := strings.ToLower(string(header))
	return strings.Contains(s, "upgrade: websocket") || strings.Contains(s, "upgrade:websocket")
}

// Serve writes an HTTP camouflage response to conn.
func Serve(conn net.Conn, cfg *Config, reqPath string) error {
	if cfg == nil {
		cfg = &Config{Type: "string"}
	}
	t := strings.ToLower(strings.TrimSpace(cfg.Type))
	if t == "" {
		t = "string"
	}
	status := cfg.StatusCode
	if status <= 0 {
		status = 200
	}
	headers := map[string]string{
		"Content-Type":  "text/html; charset=utf-8",
		"Cache-Control": "no-store",
		"Connection":    "close",
	}
	for k, v := range cfg.Headers {
		headers[k] = v
	}

	var body []byte
	switch t {
	case "off", "none", "disabled":
		return nil
	case "file":
		body = loadFile(cfg, reqPath)
	case "proxy":
		body = loadProxy(cfg, reqPath)
	default: // string
		if strings.TrimSpace(cfg.Content) != "" {
			body = []byte(cfg.Content)
		} else {
			body = []byte(defaultHTML)
		}
	}
	if body == nil {
		body = []byte(defaultHTML)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("HTTP/1.1 %d %s\r\n", status, http.StatusText(status)))
	for k, v := range headers {
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(v)
		b.WriteString("\r\n")
	}
	b.WriteString(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)))
	if _, err := io.WriteString(conn, b.String()); err != nil {
		return err
	}
	_, err := conn.Write(body)
	return err
}

func loadFile(cfg *Config, reqPath string) []byte {
	root := strings.TrimSpace(cfg.Root)
	path := strings.TrimSpace(cfg.Path)
	if root != "" {
		clean := filepath.Clean("/" + strings.TrimPrefix(reqPath, "/"))
		full := filepath.Join(root, clean)
		if !strings.HasPrefix(full, filepath.Clean(root)) {
			return nil
		}
		if data, err := os.ReadFile(full); err == nil {
			return data
		}
		index := filepath.Join(root, "index.html")
		if data, err := os.ReadFile(index); err == nil {
			return data
		}
		return nil
	}
	if path == "" {
		return nil
	}
	if v, ok := fileCache.Load(path); ok {
		return v.([]byte)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	fileCache.Store(path, data)
	return data
}

func loadProxy(cfg *Config, reqPath string) []byte {
	base := strings.TrimSpace(cfg.URL)
	if base == "" {
		return nil
	}
	u := strings.TrimRight(base, "/")
	if reqPath == "" {
		reqPath = "/"
	}
	if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/" + reqPath
	}
	resp, err := proxyClient.Get(u + reqPath)
	if err != nil {
		resp, err = proxyClient.Get(u)
		if err != nil {
			return nil
		}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil
	}
	return data
}

// ParseFromNetworkSettings extracts camouflage from raw network settings JSON map-like object.
func ParseFromMap(m map[string]any) *Config {
	if m == nil {
		return &Config{Type: "string"}
	}
	raw, ok := m["camouflage"]
	if !ok || raw == nil {
		return &Config{Type: "string"}
	}
	switch v := raw.(type) {
	case map[string]any:
		cfg := &Config{}
		if t, ok := v["type"].(string); ok {
			cfg.Type = t
		}
		if c, ok := v["content"].(string); ok {
			cfg.Content = c
		}
		if p, ok := v["path"].(string); ok {
			cfg.Path = p
		}
		if r, ok := v["root"].(string); ok {
			cfg.Root = r
		}
		if u, ok := v["url"].(string); ok {
			cfg.URL = u
		}
		if sc, ok := v["status_code"].(float64); ok {
			cfg.StatusCode = int(sc)
		}
		if h, ok := v["headers"].(map[string]any); ok {
			cfg.Headers = make(map[string]string, len(h))
			for hk, hv := range h {
				cfg.Headers[hk] = fmt.Sprint(hv)
			}
		}
		return cfg
	default:
		return &Config{Type: "string"}
	}
}
