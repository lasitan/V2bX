package agent

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
)

func (r *Runtime) StartReporter(ctx context.Context) {
	go func() {
		// Warm up sys sampler so the first published speeds/cpu are meaningful.
		if r.sys == nil {
			r.sys = newSysSampler()
		}
		_ = r.sys.Snapshot(r.agentVersion, false)

		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.reportOnce()
			}
		}
	}()
}

func (r *Runtime) reportOnce() {
	r.mu.Lock()
	if r.mode == "maintenance" {
		r.mu.Unlock()
		return
	}
	interval := r.baseConfig.PushInterval
	nodes := make([]*managedNode, 0, len(r.nodes))
	for _, n := range r.nodes {
		if n.enabled {
			nodes = append(nodes, n)
		}
	}
	r.mu.Unlock()
	if interval <= 0 {
		interval = 1
	}

	now := time.Now()

	// Host metrics every second: memory + realtime bandwidth (+ cpu).
	if err := r.ReportMachineAlive(); err != nil {
		log.WithField("err", err).Debug("agent machine alive report failed")
	}

	// Traffic paced by push_interval.
	if r.lastTrafficReport.IsZero() || now.Sub(r.lastTrafficReport) >= time.Duration(interval)*time.Second {
		r.lastTrafficReport = now
		for _, n := range nodes {
			traffic, err := r.core.GetUserTrafficSlice(n.tag, true)
			if err != nil {
				log.WithFields(log.Fields{"tag": n.tag, "err": err}).Warn("agent traffic collect failed")
				continue
			}
			if len(traffic) == 0 {
				continue
			}
			if err := r.ReportTraffic(n.snap.ID, traffic); err != nil {
				log.WithFields(log.Fields{"node_id": n.snap.ID, "err": err}).Warn("agent traffic report failed")
			}
		}
	}

	// User online devices every second.
	for _, n := range nodes {
		if n.limiter == nil {
			continue
		}
		online, err := n.limiter.GetOnlineDevice()
		if err != nil || online == nil {
			continue
		}
		byUID := make(map[int][]string)
		for _, u := range *online {
			byUID[u.UID] = append(byUID[u.UID], u.IP)
		}
		if len(byUID) == 0 {
			continue
		}
		if err := r.ReportUserAlive(n.snap.ID, byUID); err != nil {
			log.WithFields(log.Fields{"node_id": n.snap.ID, "err": err}).Warn("agent user alive report failed")
		}
	}
}
