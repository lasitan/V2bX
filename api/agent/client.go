package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	log "github.com/sirupsen/logrus"
)

type Handler func(frame Frame) error

type ClientConfig struct {
	APIHost   string
	MachineID int
	Token     string
	Path      string // default /api/agent/ws
}

type Client struct {
	cfg      ClientConfig
	dialer   *websocket.Dialer
	mu       sync.Mutex
	conn     *websocket.Conn
	handlers map[string]Handler
	closed   chan struct{}
	sendCh   chan Frame
	authed   bool
	revision *RevisionStore
	onAuthOK func()
}

func NewClient(cfg ClientConfig, revision *RevisionStore) *Client {
	if cfg.Path == "" {
		cfg.Path = "/api/agent/ws"
	}
	if revision == nil {
		revision = NewRevisionStore(0)
	}
	return &Client{
		cfg: cfg,
		dialer: &websocket.Dialer{
			HandshakeTimeout: 15 * time.Second,
			Proxy:            http.ProxyFromEnvironment,
		},
		handlers: make(map[string]Handler),
		closed:   make(chan struct{}),
		sendCh:   make(chan Frame, 128),
		revision: revision,
	}
}

func (c *Client) On(typ string, h Handler) {
	c.handlers[typ] = h
}

// SetOnAuthOK registers a callback invoked once per session after auth_ok.
func (c *Client) SetOnAuthOK(fn func()) {
	c.onAuthOK = fn
}

func (c *Client) Revision() *RevisionStore {
	return c.revision
}

func (c *Client) wsURL() (string, error) {
	return buildWSURL(c.cfg.APIHost, c.cfg.Path)
}

func (c *Client) Run(ctx context.Context) error {
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closed:
			return nil
		default:
		}
		err := c.session(ctx)
		if err == nil || ctx.Err() != nil {
			return err
		}
		log.WithField("err", err).Warn("agent wss session ended, reconnecting")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closed:
			return nil
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (c *Client) Close() {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

func (c *Client) session(ctx context.Context) error {
	wsURL, err := c.wsURL()
	if err != nil {
		return err
	}
	conn, _, err := c.dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("dial wss: %w", err)
	}
	c.mu.Lock()
	c.conn = conn
	c.authed = false
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
			c.authed = false
		}
		c.mu.Unlock()
		_ = conn.Close()
	}()

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	go func() {
		errCh <- c.writeLoop(sessionCtx, conn)
	}()
	go func() {
		errCh <- c.readLoop(sessionCtx, conn)
	}()

	if err := c.sendAuth(); err != nil {
		cancel()
		return err
	}

	select {
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	case <-c.closed:
		cancel()
		return nil
	case err := <-errCh:
		cancel()
		return err
	}
}

func (c *Client) sendAuth() error {
	f, err := newFrame(TypeAuth, "auth-1", AuthPayload{
		MachineID: c.cfg.MachineID,
		Token:     c.cfg.Token,
	})
	if err != nil {
		return err
	}
	return c.Send(f)
}

func (c *Client) Send(f Frame) error {
	select {
	case <-c.closed:
		return fmt.Errorf("client closed")
	case c.sendCh <- f:
		return nil
	default:
		return fmt.Errorf("send queue full")
	}
}

func (c *Client) Ack(id string, revision int64) error {
	payload := AckPayload{}
	if revision > 0 {
		payload.ConfigRevision = revision
	}
	f, err := newFrame(TypeAck, id, payload)
	if err != nil {
		return err
	}
	return c.Send(f)
}

func (c *Client) Nack(id, code, message string, applied int64) error {
	f, err := newFrame(TypeNack, id, NackPayload{
		Error:           code,
		Message:         message,
		AppliedRevision: applied,
	})
	if err != nil {
		return err
	}
	return c.Send(f)
}

func (c *Client) writeLoop(ctx context.Context, conn *websocket.Conn) error {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closed:
			return nil
		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return err
			}
		case f := <-c.sendCh:
			raw, err := json.Marshal(f)
			if err != nil {
				continue
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				return err
			}
		}
	}
}

func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn) error {
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closed:
			return nil
		default:
		}
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		if msgType != websocket.TextMessage {
			continue
		}
		frame, err := decodeFrame(data)
		if err != nil {
			log.WithField("err", err).Warn("agent invalid frame")
			continue
		}
		if err := c.dispatch(frame); err != nil {
			if isFatalAgentError(err) {
				return err
			}
			// apply failures must not drop the connection
			log.WithFields(log.Fields{"type": frame.Type, "id": frame.ID, "err": err}).Warn("agent handle failed")
		}
	}
}

type fatalAgentError struct{ err error }

func (e fatalAgentError) Error() string { return e.err.Error() }
func (e fatalAgentError) Unwrap() error { return e.err }

func isFatalAgentError(err error) bool {
	_, ok := err.(fatalAgentError)
	return ok
}

func (c *Client) dispatch(frame Frame) error {
	c.mu.Lock()
	authed := c.authed
	c.mu.Unlock()
	if !authed && frame.Type != TypeAuthOK && frame.Type != TypeAuthFail {
		return fatalAgentError{fmt.Errorf("unauthenticated frame type=%s", frame.Type)}
	}
	switch frame.Type {
	case TypeAuthOK:
		c.mu.Lock()
		c.authed = true
		cb := c.onAuthOK
		c.mu.Unlock()
		log.WithField("machine_id", c.cfg.MachineID).Info("agent wss authenticated")
		if cb != nil {
			cb()
		}
	case TypeAuthFail:
		var p AuthFailPayload
		_ = frame.DecodePayload(&p)
		return fatalAgentError{fmt.Errorf("auth_fail: %s %s", p.Error, p.Message)}
	case TypePing:
		f, err := newFrame(TypePong, frame.ID, map[string]any{})
		if err != nil {
			return err
		}
		return c.Send(f)
	}

	h, ok := c.handlers[frame.Type]
	if !ok {
		if frame.ID != "" {
			_ = c.Nack(frame.ID, ErrUnknownType, "unsupported type: "+frame.Type, c.revision.Get())
		}
		return nil
	}
	return h(frame)
}

// CheckAndBeginApply validates revision for config frames.
// Returns (ok, shouldAckIdempotent).
func (c *Client) CheckAndBeginApply(base, next int64) (ok bool, errCode, message string) {
	applied := c.revision.Get()
	if next > 0 && applied >= next {
		return false, ErrStaleRevision, fmt.Sprintf("already applied revision=%d config_revision=%d", applied, next)
	}
	if base > 0 && applied != base {
		return false, ErrStaleRevision, fmt.Sprintf("applied_revision=%d base_revision=%d", applied, base)
	}
	return true, "", ""
}

func (c *Client) CommitRevision(rev int64) {
	c.revision.Set(rev)
}
