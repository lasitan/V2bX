package agent

import (
	"fmt"

	apiagent "github.com/InazumaV/V2bX/api/agent"
	"github.com/InazumaV/V2bX/api/panel"
	"github.com/InazumaV/V2bX/conf"
	vCore "github.com/InazumaV/V2bX/core"
	"github.com/InazumaV/V2bX/limiter"
	log "github.com/sirupsen/logrus"
)

func (r *Runtime) applyFullSnapshot(p apiagent.SnapshotPayload) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	keep := make(map[int]struct{}, len(p.Nodes))
	for _, snap := range p.Nodes {
		keep[snap.ID] = struct{}{}
		if err := r.upsertNodeLocked(snap); err != nil {
			return err
		}
	}
	for id, n := range r.nodes {
		if _, ok := keep[id]; ok {
			continue
		}
		r.removeNodeLocked(id, n)
	}
	return nil
}

func (r *Runtime) upsertNode(snap apiagent.NodeSnapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.upsertNodeLocked(snap)
}

// optionsForNode reuses legacy Nodes Options (cert/listen/limits) when NodeID matches.
func (r *Runtime) optionsForNode(nodeID int) conf.Options {
	if opt, ok := r.legacyOptions[nodeID]; ok {
		merged := opt
		if merged.ListenIP == "" {
			merged.ListenIP = r.options.ListenIP
		}
		if merged.SendIP == "" {
			merged.SendIP = r.options.SendIP
		}
		if merged.Core == "" {
			merged.Core = r.options.Core
		}
		if merged.CoreName == "" {
			merged.CoreName = r.options.CoreName
		}
		if merged.CertConfig == nil {
			merged.CertConfig = r.options.CertConfig
		}
		return merged
	}
	return r.options
}

func (r *Runtime) upsertNodeLocked(snap apiagent.NodeSnapshot) error {
	info, err := snap.ToPanelNode(r.baseConfig.PushInterval, r.baseConfig.PullInterval)
	if err != nil {
		return err
	}
	tag := nodeTag(snap)
	users := apiagent.UsersToPanel(snap.Users)

	existing, exists := r.nodes[snap.ID]
	if exists {
		if existing.tag != "" {
			_ = r.core.DelNode(existing.tag)
			limiter.DeleteLimiter(existing.tag)
		}
	}

	if !snap.Enabled || r.mode == "maintenance" {
		r.nodes[snap.ID] = &managedNode{
			snap:    snap,
			info:    info,
			users:   users,
			tag:     tag,
			enabled: false,
		}
		log.WithFields(log.Fields{"node_id": snap.ID, "tag": tag, "enabled": false}).Info("agent node stored (disabled)")
		return nil
	}

	opts := r.optionsForNode(snap.ID)
	l := limiter.AddLimiter(tag, &opts.LimitConfig, users, map[int]int{})
	if err := l.UpdateRule(&info.Rules); err != nil {
		limiter.DeleteLimiter(tag)
		return fmt.Errorf("update rule: %w", err)
	}
	if err := r.core.AddNode(tag, info, &opts); err != nil {
		limiter.DeleteLimiter(tag)
		return fmt.Errorf("add node: %w", err)
	}
	if len(users) > 0 {
		if _, err := r.core.AddUsers(&vCore.AddUsersParams{
			Tag:      tag,
			Users:    users,
			NodeInfo: info,
		}); err != nil {
			_ = r.core.DelNode(tag)
			limiter.DeleteLimiter(tag)
			return fmt.Errorf("add users: %w", err)
		}
	}
	r.nodes[snap.ID] = &managedNode{
		snap:    snap,
		info:    info,
		users:   users,
		tag:     tag,
		enabled: true,
		limiter: l,
	}
	log.WithFields(log.Fields{
		"node_id": snap.ID,
		"tag":     tag,
		"type":    snap.Type,
		"users":   len(users),
	}).Info("agent node applied")
	return nil
}

func (r *Runtime) removeNodeLocked(id int, n *managedNode) {
	if n == nil {
		return
	}
	if n.tag != "" {
		_ = r.core.DelNode(n.tag)
		limiter.DeleteLimiter(n.tag)
	}
	delete(r.nodes, id)
	log.WithField("node_id", id).Info("agent node removed")
}

func (r *Runtime) applyUsersPush(n apiagent.UsersPushNode) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	mn, ok := r.nodes[n.ID]
	if !ok || mn.info == nil {
		return fmt.Errorf("node %d not found", n.ID)
	}
	if !mn.enabled {
		// update local user list only
		mn.users = mergeUsers(mn.users, apiagent.UsersToPanel(n.Upsert), n.Remove)
		return nil
	}

	removeSet := make(map[int]struct{}, len(n.Remove))
	for _, id := range n.Remove {
		removeSet[id] = struct{}{}
	}
	var deleted []panel.UserInfo
	kept := make([]panel.UserInfo, 0, len(mn.users))
	for _, u := range mn.users {
		if _, drop := removeSet[u.Id]; drop {
			deleted = append(deleted, u)
			continue
		}
		kept = append(kept, u)
	}
	added := apiagent.UsersToPanel(n.Upsert)
	if len(deleted) > 0 {
		_ = r.core.DelUsers(deleted, mn.tag, mn.info)
	}
	if len(added) > 0 {
		if _, err := r.core.AddUsers(&vCore.AddUsersParams{
			Tag:      mn.tag,
			Users:    added,
			NodeInfo: mn.info,
		}); err != nil {
			return err
		}
	}
	if mn.limiter != nil {
		mn.limiter.UpdateUser(mn.tag, added, deleted)
	}
	mn.users = mergeUsers(kept, added, nil)
	return nil
}

func mergeUsers(base, upsert []panel.UserInfo, remove []int) []panel.UserInfo {
	removeSet := make(map[int]struct{}, len(remove))
	for _, id := range remove {
		removeSet[id] = struct{}{}
	}
	byID := make(map[int]panel.UserInfo, len(base)+len(upsert))
	for _, u := range base {
		if _, drop := removeSet[u.Id]; drop {
			continue
		}
		byID[u.Id] = u
	}
	for _, u := range upsert {
		byID[u.Id] = u
	}
	out := make([]panel.UserInfo, 0, len(byID))
	for _, u := range byID {
		out = append(out, u)
	}
	return out
}

func (r *Runtime) setNodeEnabled(id int, enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[id]
	if !ok {
		return fmt.Errorf("node %d not found", id)
	}
	if n.enabled == enabled {
		return nil
	}
	n.snap.Enabled = enabled
	if !enabled {
		if n.tag != "" {
			_ = r.core.DelNode(n.tag)
			limiter.DeleteLimiter(n.tag)
		}
		n.enabled = false
		n.limiter = nil
		return nil
	}
	return r.upsertNodeLocked(n.snap)
}

func (r *Runtime) reloadNode(id int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[id]
	if !ok {
		return fmt.Errorf("node %d not found", id)
	}
	return r.upsertNodeLocked(n.snap)
}

func (r *Runtime) ReattachAll() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range r.nodes {
		if !n.enabled {
			continue
		}
		if err := r.upsertNodeLocked(n.snap); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) reattachAll() error {
	return r.ReattachAll()
}

func (r *Runtime) removeUserEverywhere(uid int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range r.nodes {
		var deleted []panel.UserInfo
		kept := make([]panel.UserInfo, 0, len(n.users))
		for _, u := range n.users {
			if u.Id == uid {
				deleted = append(deleted, u)
				continue
			}
			kept = append(kept, u)
		}
		if len(deleted) == 0 {
			continue
		}
		if n.enabled && n.info != nil {
			_ = r.core.DelUsers(deleted, n.tag, n.info)
			if n.limiter != nil {
				n.limiter.UpdateUser(n.tag, nil, deleted)
			}
		}
		n.users = kept
	}
	return nil
}
