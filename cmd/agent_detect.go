package cmd

import (
	"context"
	"time"

	apiagent "github.com/InazumaV/V2bX/api/agent"
	"github.com/InazumaV/V2bX/conf"
	log "github.com/sirupsen/logrus"
)

// detectAgentMode probes panel gRPC and decides whether to use Agent control plane.
// UniProxy HTTP has been removed: mode=http is refused; auto falls back only means
// "keep retrying gRPC" when credentials exist, otherwise refuse to start HTTP nodes.
func detectAgentMode(c *conf.Conf, configPath string) bool {
	mode := c.AgentConfig.ResolvedMode()
	switch mode {
	case conf.AgentModeHTTP:
		log.Error("Agent mode=http is no longer supported (UniProxy HTTP removed); forcing gRPC")
		return true
	case conf.AgentModeGRPC, conf.AgentModeAuto:
	default:
		mode = conf.AgentModeAuto
	}
	forceGRPC := mode == conf.AgentModeGRPC

	if c.AgentConfig.APIHost == "" || c.AgentConfig.Token == "" {
		if forceGRPC {
			log.Error("Agent mode=grpc but ApiHost/Token missing")
			return true
		}
		log.Debug("Agent auto-detect skipped: no ApiHost/Token from config/Nodes")
		return false
	}

	timeout := time.Duration(c.AgentConfig.ProbeTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	candidates := c.MachineIDCandidates()
	if len(candidates) == 0 {
		if forceGRPC {
			log.Warn("Agent mode=grpc: no MachineID candidate; staying on gRPC")
			return true
		}
		log.WithField("mode", mode).Warn("Agent probe skipped: no MachineID/NodeID candidate")
		return false
	}

	ctx := context.Background()
	var lastReason string
	for _, mid := range candidates {
		res := apiagent.ProbeAuth(ctx, apiagent.ClientConfig{
			APIHost:   c.AgentConfig.APIHost,
			MachineID: mid,
			Token:     c.AgentConfig.Token,
			GrpcPort:  c.AgentConfig.GrpcPort,
			Insecure:  c.AgentConfig.Insecure,
		}, timeout)
		if res.OK {
			c.AgentConfig.MachineID = mid
			c.AgentConfig.Enabled = true
			c.AgentConfig.Mode = conf.AgentModeGRPC
			persistAgentLock(configPath, c.AgentConfig)
			log.WithFields(log.Fields{
				"mode":       mode,
				"machine_id": mid,
				"api_host":   c.AgentConfig.APIHost,
				"grpc_port":  c.AgentConfig.GrpcPort,
			}).Info("Agent gRPC detected and authenticated; locked Mode=grpc")
			return true
		}
		lastReason = res.Reason
		log.WithFields(log.Fields{
			"machine_id": mid,
			"reason":     res.Reason,
		}).Info("Agent gRPC probe failed for candidate")
	}

	if forceGRPC {
		log.WithField("reason", lastReason).Warn("Agent mode=grpc probe failed; staying on gRPC (no HTTP fallback)")
		return true
	}
	// Even in auto mode, do not fall back to UniProxy HTTP — keep trying gRPC path.
	log.WithField("reason", lastReason).Warn("Agent gRPC unavailable; refusing UniProxy HTTP fallback")
	return true
}

func persistAgentLock(configPath string, a conf.AgentConfig) {
	if configPath == "" {
		return
	}
	if err := conf.PersistAgentControlPlane(configPath, a); err != nil {
		log.WithField("err", err).Warn("persist Agent Mode=grpc failed")
		return
	}
	log.WithField("path", configPath).Info("config locked to Agent gRPC (Mode=grpc, Nodes cleared)")
}
