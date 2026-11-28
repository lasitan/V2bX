package conf

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PersistAgentControlPlane locks the local config onto Agent gRPC:
//   - Agent.Mode = grpc
//   - writes ApiHost / MachineID / Token / GrpcPort / Core used for reconnect
//   - removes Nodes (panel-owned fields must not stay as local config entries)
//
// Idempotent: no-op when already Mode=grpc, credentials match, and Nodes is absent/empty.
func PersistAgentControlPlane(path string, a AgentConfig) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("empty config path")
	}
	if strings.TrimSpace(a.APIHost) == "" || a.MachineID <= 0 || strings.TrimSpace(a.Token) == "" {
		return fmt.Errorf("incomplete agent credentials for persist")
	}
	if a.Path == "" {
		a.Path = "/api/agent/ws"
	}
	if a.GrpcPort <= 0 {
		a.GrpcPort = 50051
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("parse config for persist: %w", err)
	}

	needWrite := false
	var existing AgentConfig
	if ar, ok := root["Agent"]; ok && len(ar) > 0 {
		_ = json.Unmarshal(ar, &existing)
	}
	existingMode := strings.ToLower(strings.TrimSpace(existing.Mode))
	if existingMode == AgentModeWSS {
		existingMode = AgentModeGRPC
	}
	if existingMode != AgentModeGRPC ||
		existing.APIHost != a.APIHost ||
		existing.MachineID != a.MachineID ||
		existing.Token != a.Token ||
		(existing.GrpcPort > 0 && a.GrpcPort > 0 && existing.GrpcPort != a.GrpcPort) {
		needWrite = true
	}
	if nodesRaw, ok := root["Nodes"]; ok {
		var nodes []json.RawMessage
		if err := json.Unmarshal(nodesRaw, &nodes); err == nil && len(nodes) > 0 {
			needWrite = true
		} else if string(nodesRaw) != "null" && strings.TrimSpace(string(nodesRaw)) != "[]" {
			// keep needing write if Nodes key exists with content we want gone
			trimmed := strings.TrimSpace(string(nodesRaw))
			if trimmed != "[]" && trimmed != "null" && trimmed != "" {
				needWrite = true
			}
		}
	}
	if !needWrite {
		return nil
	}

	agentObj := map[string]any{
		"Mode":      AgentModeGRPC,
		"ApiHost":   a.APIHost,
		"MachineID": a.MachineID,
		"Token":     a.Token,
		"GrpcPort":  a.GrpcPort,
		"Insecure":  a.Insecure,
	}
	if a.Core != "" {
		agentObj["Core"] = a.Core
	}
	if a.CoreName != "" {
		agentObj["CoreName"] = a.CoreName
	}
	if a.ProbeTimeoutSec > 0 {
		agentObj["ProbeTimeoutSec"] = a.ProbeTimeoutSec
	}
	agentRaw, err := json.Marshal(agentObj)
	if err != nil {
		return err
	}
	root["Agent"] = agentRaw
	delete(root, "Nodes")

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err = tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}
