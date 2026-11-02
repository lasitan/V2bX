package cmd

import (
	"context"
	"time"

	apiagent "github.com/InazumaV/V2bX/api/agent"
	"github.com/InazumaV/V2bX/conf"
	log "github.com/sirupsen/logrus"
)

// detectAgentMode probes panel WSS and decides whether to use Agent control plane.
// Mode=wss never falls back to UniProxy HTTP. Mode=auto falls back only before first success;
// a successful auth persists Mode=wss and strips Nodes from the config file.
func detectAgentMode(c *conf.Conf, configPath string) bool {
	mode := c.AgentConfig.ResolvedMode()
	switch mode {
	case conf.AgentModeHTTP:
		log.Info("Agent mode=http, using UniProxy HTTP")
		return false
	case conf.AgentModeWSS, conf.AgentModeAuto:
	default:
		mode = conf.AgentModeAuto
	}
	forceWSS := mode == conf.AgentModeWSS

	if c.AgentConfig.APIHost == "" || c.AgentConfig.Token == "" {
		if forceWSS {
			log.Error("Agent mode=wss but ApiHost/Token missing; refusing UniProxy HTTP")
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
		if forceWSS {
			log.Warn("Agent mode=wss: no MachineID candidate; staying on WSS (no HTTP fallback)")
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
			Path:      c.AgentConfig.Path,
		}, timeout)
		if res.OK {
			c.AgentConfig.MachineID = mid
			c.AgentConfig.Enabled = true
			c.AgentConfig.Mode = conf.AgentModeWSS
			persistAgentLock(configPath, c.AgentConfig)
			log.WithFields(log.Fields{
				"mode":       mode,
				"machine_id": mid,
				"api_host":   c.AgentConfig.APIHost,
			}).Info("Agent WSS detected and authenticated; locked Mode=wss (Nodes removed from config)")
			return true
		}
		lastReason = res.Reason
		log.WithFields(log.Fields{
			"machine_id": mid,
			"reason":     res.Reason,
		}).Info("Agent WSS probe failed for candidate")
	}

	if forceWSS {
		log.WithField("reason", lastReason).Warn("Agent mode=wss probe failed; staying on WSS (no HTTP fallback)")
		return true
	}
	log.WithField("reason", lastReason).Info("Agent WSS unavailable; using UniProxy HTTP")
	return false
}

func persistAgentLock(configPath string, a conf.AgentConfig) {
	if configPath == "" {
		return
	}
	if err := conf.PersistAgentControlPlane(configPath, a); err != nil {
		log.WithField("err", err).Warn("persist Agent Mode=wss failed")
		return
	}
	log.WithField("path", configPath).Info("config locked to Agent WSS (Mode=wss, Nodes cleared)")
}
