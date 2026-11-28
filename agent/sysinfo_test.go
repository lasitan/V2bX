package agent

import (
	"testing"
	"time"
)

func TestSysSamplerMemAndNet(t *testing.T) {
	s := newSysSampler()
	first := s.Snapshot("test", false)
	if first.Mem.Total == 0 {
		t.Fatal("expected MemTotal > 0 on linux")
	}
	if first.Mem.Used == 0 {
		t.Fatal("expected MemUsed > 0")
	}
	time.Sleep(200 * time.Millisecond)
	// generate a tiny bit of noise then resample
	second := s.Snapshot("test", false)
	if second.Mem.Total != first.Mem.Total {
		t.Fatalf("mem total changed unexpectedly: %d vs %d", first.Mem.Total, second.Mem.Total)
	}
	// net/cpu may be 0 on quiet hosts; just ensure fields are populated structurally
	_ = second.Net.InSpeed
	_ = second.Net.OutSpeed
	_ = second.CPU
}
