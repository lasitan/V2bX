package agent

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/InazumaV/V2bX/api/grpcagent/v1"
	"google.golang.org/grpc"
)

type probeServer struct {
	agentv1.UnimplementedAgentControlServer
	fail bool
}

func (s *probeServer) Connect(stream agentv1.AgentControl_ConnectServer) error {
	msg, err := stream.Recv()
	if err != nil {
		return err
	}
	if msg.Type != TypeAuth {
		return nil
	}
	if s.fail {
		return stream.Send(&agentv1.PanelFrame{
			V:           ProtocolVersion,
			Type:        TypeAuthFail,
			Id:          msg.Id,
			Ts:          time.Now().Unix(),
			PayloadJson: `{"error":"UNAUTHORIZED","message":"bad"}`,
		})
	}
	if err := stream.Send(&agentv1.PanelFrame{
		V:           ProtocolVersion,
		Type:        TypeAuthOK,
		Id:          msg.Id,
		Ts:          time.Now().Unix(),
		PayloadJson: `{"machine_id":12,"server_time":1}`,
	}); err != nil {
		return err
	}
	// keep stream briefly
	_, _ = stream.Recv()
	return io.EOF
}

func startProbeGRPC(t *testing.T, fail bool) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	agentv1.RegisterAgentControlServer(s, &probeServer{fail: fail})
	go s.Serve(ln)
	return ln.Addr().String(), func() {
		s.Stop()
		_ = ln.Close()
	}
}

func TestProbeAuthOK(t *testing.T) {
	addr, stop := startProbeGRPC(t, false)
	defer stop()
	host, port, _ := strings.Cut(addr, ":")
	_ = host
	res := ProbeAuth(context.Background(), ClientConfig{
		APIHost:   "http://" + addr,
		MachineID: 12,
		Token:     "tok",
		GrpcPort:  atoiPort(port),
	}, 2*time.Second)
	if !res.OK {
		t.Fatalf("%+v", res)
	}
}

func TestProbeAuthFail(t *testing.T) {
	addr, stop := startProbeGRPC(t, true)
	defer stop()
	_, port, _ := strings.Cut(addr, ":")
	res := ProbeAuth(context.Background(), ClientConfig{
		APIHost:   "http://" + addr,
		MachineID: 1,
		Token:     "x",
		GrpcPort:  atoiPort(port),
	}, 2*time.Second)
	if res.OK {
		t.Fatal("expected fail")
	}
	if !strings.Contains(res.Reason, "auth_fail") {
		t.Fatal(res.Reason)
	}
}

func atoiPort(p string) int {
	var n int
	for _, c := range p {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
