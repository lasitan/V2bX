package agent

import (
	"encoding/json"
	"testing"
)

func TestDecodeFrameVersion(t *testing.T) {
	raw := []byte(`{"v":2,"type":"ping","id":"p1","ts":1,"payload":{}}`)
	f, err := decodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != TypePing || f.ID != "p1" {
		t.Fatalf("unexpected frame: %+v", f)
	}
}

func TestDecodeFrameBadVersion(t *testing.T) {
	raw := []byte(`{"v":1,"type":"ping","payload":{}}`)
	if _, err := decodeFrame(raw); err == nil {
		t.Fatal("expected version error")
	}
}

func TestRevisionStore(t *testing.T) {
	s := NewRevisionStore(10)
	if s.Get() != 10 {
		t.Fatal(s.Get())
	}
	s.Set(42)
	if s.Get() != 42 {
		t.Fatal(s.Get())
	}
}

func TestCheckAndBeginApply(t *testing.T) {
	c := NewClient(ClientConfig{APIHost: "http://127.0.0.1", MachineID: 1, Token: "t"}, NewRevisionStore(10))
	ok, code, _ := c.CheckAndBeginApply(10, 11)
	if !ok {
		t.Fatalf("expected ok, got %s", code)
	}
	ok, code, _ = c.CheckAndBeginApply(9, 11)
	if ok || code != ErrStaleRevision {
		t.Fatalf("expected STALE_REVISION, got ok=%v code=%s", ok, code)
	}
	c.CommitRevision(11)
	ok, code, _ = c.CheckAndBeginApply(11, 11)
	if ok || code != ErrStaleRevision {
		t.Fatalf("expected already-applied stale, got ok=%v code=%s", ok, code)
	}
}

func TestNewFramePayload(t *testing.T) {
	f, err := newFrame(TypeAck, "x", AckPayload{ConfigRevision: 3})
	if err != nil {
		t.Fatal(err)
	}
	var p AckPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.ConfigRevision != 3 {
		t.Fatal(p.ConfigRevision)
	}
}
