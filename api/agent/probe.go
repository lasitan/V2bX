package agent

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"time"

	agentv1 "github.com/InazumaV/V2bX/api/grpcagent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

type ProbeResult struct {
	OK        bool
	MachineID int
	Reason    string
}

// ProbeAuth dials Agent gRPC Connect and performs one auth round-trip.
func ProbeAuth(ctx context.Context, cfg ClientConfig, timeout time.Duration) ProbeResult {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if cfg.GrpcPort <= 0 {
		cfg.GrpcPort = 50051
	}
	if strings.TrimSpace(cfg.APIHost) == "" || cfg.MachineID <= 0 || strings.TrimSpace(cfg.Token) == "" {
		return ProbeResult{Reason: "missing api_host/machine_id/token"}
	}

	target, useTLS, err := resolveGrpcTarget(cfg.APIHost, cfg.GrpcPort)
	if err != nil {
		return ProbeResult{Reason: err.Error()}
	}

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var dialOpts []grpc.DialOption
	if useTLS && !cfg.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS12,
		})))
	} else if useTLS && cfg.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS12,
		})))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		return ProbeResult{Reason: "dial: " + err.Error()}
	}
	defer conn.Close()

	stream, err := agentv1.NewAgentControlClient(conn).Connect(probeCtx)
	if err != nil {
		return ProbeResult{Reason: "connect: " + err.Error()}
	}
	defer stream.CloseSend()

	authFrame, err := newFrame(TypeAuth, "probe-auth", AuthPayload{
		MachineID: cfg.MachineID,
		Token:     cfg.Token,
	})
	if err != nil {
		return ProbeResult{Reason: err.Error()}
	}
	msg, err := frameToProto(authFrame)
	if err != nil {
		return ProbeResult{Reason: err.Error()}
	}
	if err := stream.Send(msg); err != nil {
		return ProbeResult{Reason: "write auth: " + err.Error()}
	}

	for {
		resp, err := stream.Recv()
		if err != nil {
			return ProbeResult{Reason: "read: " + err.Error()}
		}
		frame, err := protoToFrame(resp)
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
		}
	}
}

// buildWSURL kept for tests / legacy helpers.
func buildWSURL(apiHost, path string) (string, error) {
	host := strings.TrimSpace(apiHost)
	if host == "" {
		return "", fmt.Errorf("empty API host")
	}
	if path == "" {
		path = "/api/agent/ws"
	}
	return host + path, nil
}
