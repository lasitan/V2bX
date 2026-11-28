package camouflage

import (
	"fmt"
	"net"
	"net/http"
	"sync"
)

var (
	localMu   sync.Mutex
	localAddr string
	localSrv  *http.Server
)

// EnsureLocalHTTP starts (once) a loopback HTTP server that serves default camouflage pages.
// Returns host:port suitable for xray fallback Dest.
func EnsureLocalHTTP(cfg *Config) (string, error) {
	localMu.Lock()
	defer localMu.Unlock()
	if localAddr != "" {
		return localAddr, nil
	}
	if cfg == nil {
		cfg = &Config{Type: "string"}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		status := 200
		if cfg.StatusCode > 0 {
			status = cfg.StatusCode
		}
		body := []byte(defaultHTML)
		if cfg.Type == "string" && cfg.Content != "" {
			body = []byte(cfg.Content)
		} else if cfg.Type == "file" {
			if b := loadFile(cfg, r.URL.Path); b != nil {
				body = b
			}
		} else if cfg.Type == "proxy" {
			if b := loadProxy(cfg, r.URL.Path); b != nil {
				body = b
			}
		}
		for k, v := range cfg.Headers {
			w.Header().Set(k, v)
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	localSrv = srv
	localAddr = ln.Addr().String()
	return localAddr, nil
}

// LocalAddr returns the current camouflage listener address if started.
func LocalAddr() string {
	localMu.Lock()
	defer localMu.Unlock()
	return localAddr
}

func FormatFallbackDest(addr string) string {
	if addr == "" {
		return ""
	}
	return fmt.Sprintf("%s", addr)
}
