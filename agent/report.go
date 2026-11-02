package agent

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
)

func (r *Runtime) StartReporter(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(60 * time.Second)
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
		interval = 60
	}
	_ = interval

	for _, n := range nodes {
		traffic, err := r.core.GetUserTrafficSlice(n.tag, true)
		if err != nil {
			log.WithFields(log.Fields{"tag": n.tag, "err": err}).Warn("agent traffic collect failed")
			continue
		}
		if err := r.ReportTraffic(n.snap.ID, traffic); err != nil {
			log.WithFields(log.Fields{"node_id": n.snap.ID, "err": err}).Warn("agent traffic report failed")
		}
		if n.limiter != nil {
			online, err := n.limiter.GetOnlineDevice()
			if err == nil && online != nil {
				byUID := make(map[int][]string)
				for _, u := range *online {
					byUID[u.UID] = append(byUID[u.UID], u.IP)
				}
				if err := r.ReportAlive(n.snap.ID, byUID); err != nil {
					log.WithFields(log.Fields{"node_id": n.snap.ID, "err": err}).Warn("agent alive report failed")
				}
			}
		}
	}
}
