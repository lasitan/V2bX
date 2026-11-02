package cmd

import (
	"context"
	"time"

	apiagent "github.com/InazumaV/V2bX/api/agent"
	"github.com/InazumaV/V2bX/conf"
	log "github.com/sirupsen/logrus"
)

// detectAgentMode probes panel WSS and decides whether to use Agent control plane.
func detectAgentMode(c *conf.Conf) bool {
	mode := c.AgentConfig.ResolvedMode()
	switch mode {
	case conf.AgentModeHTTP:
		log.Info("Agent mode=http, using UniProxy HTTP")
		return false
	case conf.AgentModeWSS, conf.AgentModeAuto:
	default:
		mode = conf.AgentModeAuto
	}

	if c.AgentConfig.APIHost == "" || c.AgentConfig.Token == "" {
		if mode == conf.AgentModeWSS {
			log.Warn("Agent mode=wss but ApiHost/Token missing; fallback UniProxy HTTP")
		} else {
			log.Debug("Agent auto-detect skipped: no ApiHost/Token from config/Nodes")
		}
		return false
	}

	timeout := time.Duration(c.AgentConfig.ProbeTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	candidates := c.MachineIDCandidates()
	if len(candidates) == 0 {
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
			log.WithFields(log.Fields{
				"mode":       mode,
				"machine_id": mid,
				"api_host":   c.AgentConfig.APIHost,
			}).Info("Agent WSS detected and authenticated")
			return true
		}
		lastReason = res.Reason
		log.WithFields(log.Fields{
			"machine_id": mid,
			"reason":     res.Reason,
		}).Debug("Agent WSS probe failed for candidate")
	}

	if mode == conf.AgentModeWSS {
		log.WithField("reason", lastReason).Warn("Agent mode=wss probe failed; fallback UniProxy HTTP")
	} else {
		log.WithField("reason", lastReason).Info("Agent WSS unavailable; using UniProxy HTTP")
	}
	return false
}
