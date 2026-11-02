package agent

import (
	"encoding/json"
	"fmt"
	"time"
)

const ProtocolVersion = 2

// Frame is the Agent WSS v2 envelope.
type Frame struct {
	V       int             `json:"v"`
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	TS      int64           `json:"ts"`
	Payload json.RawMessage `json:"payload"`
}

func NewReportFrame(typ, id string, payload any) (Frame, error) {
	return newFrame(typ, id, payload)
}

func newFrame(typ, id string, payload any) (Frame, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Frame{}, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	return Frame{
		V:       ProtocolVersion,
		Type:    typ,
		ID:      id,
		TS:      time.Now().Unix(),
		Payload: raw,
	}, nil
}

func decodeFrame(data []byte) (Frame, error) {
	var f Frame
	if err := json.Unmarshal(data, &f); err != nil {
		return Frame{}, fmt.Errorf("decode frame: %w", err)
	}
	if f.V != ProtocolVersion {
		return Frame{}, fmt.Errorf("unsupported protocol version: %d", f.V)
	}
	if f.Type == "" {
		return Frame{}, fmt.Errorf("missing frame type")
	}
	if len(f.Payload) == 0 {
		f.Payload = []byte("{}")
	}
	return f, nil
}

func (f Frame) DecodePayload(dst any) error {
	return json.Unmarshal(f.Payload, dst)
}
