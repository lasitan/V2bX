package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	agentv1 "github.com/InazumaV/V2bX/api/grpcagent/v1"
	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding/gzip"
)

func init() {
	_ = gzip.Name
}

type Handler func(frame Frame) error

type ClientConfig struct {
	APIHost   string
	MachineID int
	Token     string
	Path      string // legacy WSS path (ignored for gRPC)
	GrpcPort  int    // default 50051
	Insecure  bool   // skip TLS verify / use plaintext when scheme is http
}

type Client struct {
	cfg      ClientConfig
	mu       sync.Mutex
	conn     *grpc.ClientConn
	stream   agentv1.AgentControl_ConnectClient
	handlers map[string]Handler
	closed   chan struct{}
	sendCh   chan Frame
	authed   bool
	revision *RevisionStore
	onAuthOK func()
}

func NewClient(cfg ClientConfig, revision *RevisionStore) *Client {
	if cfg.GrpcPort <= 0 {
		cfg.GrpcPort = 50051
	}
	if revision == nil {
		revision = NewRevisionStore(0)
	}
	return &Client{
		cfg:      cfg,
		handlers: make(map[string]Handler),
		closed:   make(chan struct{}),
		sendCh:   make(chan Frame, 256),
		revision: revision,
	}
}

func (c *Client) On(typ string, h Handler) {
	c.handlers[typ] = h
}

func (c *Client) SetOnAuthOK(fn func()) {
	c.onAuthOK = fn
}

func (c *Client) Revision() *RevisionStore {
	return c.revision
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
		log.WithField("err", err).Warn("agent grpc session ended, reconnecting")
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
	if c.stream != nil {
		_ = c.stream.CloseSend()
		c.stream = nil
	}
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

func (c *Client) session(ctx context.Context) error {
	target, useTLS, err := resolveGrpcTarget(c.cfg.APIHost, c.cfg.GrpcPort)
	if err != nil {
		return err
	}
	dialOpts := []grpc.DialOption{
		grpc.WithDefaultCallOptions(grpc.UseCompressor(gzip.Name)),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(32 * 1024 * 1024)),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(32 * 1024 * 1024)),
	}
	if useTLS && !c.cfg.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS12,
		})))
	} else if useTLS && c.cfg.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS12,
		})))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		return fmt.Errorf("dial grpc: %w", err)
	}
	stream, err := agentv1.NewAgentControlClient(conn).Connect(ctx)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("connect stream: %w", err)
	}

	c.mu.Lock()
	c.conn = conn
	c.stream = stream
	c.authed = false
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.stream == stream {
			c.stream = nil
			c.authed = false
		}
		if c.conn == conn {
			c.conn = nil
		}
		c.mu.Unlock()
		_ = stream.CloseSend()
		_ = conn.Close()
	}()

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	go func() {
		errCh <- c.writeLoop(sessionCtx, stream)
	}()
	go func() {
		errCh <- c.readLoop(sessionCtx, stream)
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

func (c *Client) writeLoop(ctx context.Context, stream agentv1.AgentControl_ConnectClient) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closed:
			return nil
		case f := <-c.sendCh:
			msg, err := frameToProto(f)
			if err != nil {
				continue
			}
			if err := stream.Send(msg); err != nil {
				return err
			}
		}
	}
}

func (c *Client) readLoop(ctx context.Context, stream agentv1.AgentControl_ConnectClient) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closed:
			return nil
		default:
		}
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		frame, err := protoToFrame(msg)
		if err != nil {
			log.WithField("err", err).Warn("agent invalid grpc frame")
			continue
		}
		if err := c.dispatch(frame); err != nil {
			if isFatalAgentError(err) {
				return err
			}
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
		log.WithField("machine_id", c.cfg.MachineID).Info("agent grpc authenticated")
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

func frameToProto(f Frame) (*agentv1.AgentFrame, error) {
	payload := f.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	return &agentv1.AgentFrame{
		V:           int32(f.V),
		Type:        f.Type,
		Id:          f.ID,
		Ts:          f.TS,
		PayloadJson: string(payload),
	}, nil
}

func protoToFrame(msg *agentv1.PanelFrame) (Frame, error) {
	if msg == nil {
		return Frame{}, fmt.Errorf("nil panel frame")
	}
	if int(msg.V) != ProtocolVersion && msg.V != 0 {
		return Frame{}, fmt.Errorf("unsupported protocol version: %d", msg.V)
	}
	if msg.Type == "" {
		return Frame{}, fmt.Errorf("missing frame type")
	}
	payload := []byte(msg.PayloadJson)
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	if !json.Valid(payload) {
		return Frame{}, fmt.Errorf("invalid payload_json")
	}
	return Frame{
		V:       ProtocolVersion,
		Type:    msg.Type,
		ID:      msg.Id,
		TS:      msg.Ts,
		Payload: payload,
	}, nil
}

func resolveGrpcTarget(apiHost string, grpcPort int) (target string, useTLS bool, err error) {
	host := strings.TrimSpace(apiHost)
	if host == "" {
		return "", false, fmt.Errorf("empty API host")
	}
	useTLS = true
	plain := false
	if strings.HasPrefix(host, "http://") {
		useTLS = false
		plain = true
		host = strings.TrimPrefix(host, "http://")
	} else if strings.HasPrefix(host, "https://") {
		useTLS = true
		host = strings.TrimPrefix(host, "https://")
	} else if strings.HasPrefix(host, "grpc://") {
		useTLS = false
		plain = true
		host = strings.TrimPrefix(host, "grpc://")
	} else if strings.HasPrefix(host, "grpcs://") {
		useTLS = true
		host = strings.TrimPrefix(host, "grpcs://")
	}
	host = strings.TrimRight(host, "/")
	// strip path if present
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	h, p, splitErr := net.SplitHostPort(host)
	if splitErr == nil {
		// already has port — if it's the panel HTTP port, replace with grpc port
		if p == "80" || p == "443" || p == "3000" || p == "4430" {
			if grpcPort <= 0 {
				grpcPort = 50051
			}
			return net.JoinHostPort(h, fmt.Sprintf("%d", grpcPort)), useTLS && !plain, nil
		}
		return host, useTLS && !plain, nil
	}
	if grpcPort <= 0 {
		grpcPort = 50051
	}
	return net.JoinHostPort(host, fmt.Sprintf("%d", grpcPort)), useTLS && !plain, nil
}
