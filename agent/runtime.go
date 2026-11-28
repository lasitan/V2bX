package agent

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	apiagent "github.com/InazumaV/V2bX/api/agent"
	"github.com/InazumaV/V2bX/api/panel"
	"github.com/InazumaV/V2bX/conf"
	vCore "github.com/InazumaV/V2bX/core"
	"github.com/InazumaV/V2bX/limiter"
	log "github.com/sirupsen/logrus"
)

type Runtime struct {
	cfg               conf.AgentConfig
	core              vCore.Core
	client            *apiagent.Client
	startedAt         time.Time
	mu                sync.Mutex
	mode              string
	nodes             map[int]*managedNode
	baseConfig        apiagent.BaseConfig
	options           conf.Options
	onCoreRestart     func() error
	onAuthed          func()
	lastTrafficReport time.Time
	sys               *sysSampler
	agentVersion      string
}

type managedNode struct {
	snap     apiagent.NodeSnapshot
	info     *panel.NodeInfo
	users    []panel.UserInfo
	tag      string
	enabled  bool
	limiter  *limiter.Limiter
}

func NewRuntime(cfg conf.AgentConfig, core vCore.Core, localOpts conf.Options) *Runtime {
	opts := localOpts
	if opts.ListenIP == "" {
		opts.ListenIP = "0.0.0.0"
	}
	if opts.SendIP == "" {
		opts.SendIP = "0.0.0.0"
	}
	if opts.CertConfig == nil {
		opts.CertConfig = conf.NewCertConfig()
	}
	if cfg.Core != "" {
		opts.Core = cfg.Core
	}
	if cfg.CoreName != "" {
		opts.CoreName = cfg.CoreName
	}
	if opts.Core == "" {
		opts.Core = "sing"
	}
	r := &Runtime{
		cfg:          cfg,
		core:         core,
		startedAt:    time.Now(),
		mode:         "normal",
		nodes:        make(map[int]*managedNode),
		options:      opts,
		sys:          newSysSampler(),
		agentVersion: envOr("V2BX_AGENT_VERSION", "0.4.0-grpc"),
	}
	r.client = apiagent.NewClient(apiagent.ClientConfig{
		APIHost:   cfg.APIHost,
		MachineID: cfg.MachineID,
		Token:     cfg.Token,
		Path:      cfg.Path,
		GrpcPort:  cfg.GrpcPort,
		Insecure:  cfg.Insecure,
	}, apiagent.NewRevisionStore(0))
	r.client.SetOnAuthOK(func() {
		if r.onAuthed != nil {
			r.onAuthed()
		}
	})
	r.registerHandlers()
	return r
}

func (r *Runtime) SetCoreRestarter(fn func() error) {
	r.onCoreRestart = fn
}

// SetOnAuthed runs after each successful gRPC auth (e.g. persist Mode=grpc).
func (r *Runtime) SetOnAuthed(fn func()) {
	r.onAuthed = fn
}

func (r *Runtime) SetCore(core vCore.Core) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.core = core
}

func (r *Runtime) Run(ctx context.Context) error {
	log.WithFields(log.Fields{
		"machine_id": r.cfg.MachineID,
		"api_host":   r.cfg.APIHost,
		"grpc_port":  r.cfg.GrpcPort,
	}).Info("agent grpc v2 control plane starting")
	return r.client.Run(ctx)
}

func (r *Runtime) Close() {
	r.client.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, n := range r.nodes {
		if n.tag != "" {
			_ = r.core.DelNode(n.tag)
			limiter.DeleteLimiter(n.tag)
		}
		delete(r.nodes, id)
	}
}

func (r *Runtime) registerHandlers() {
	r.client.On(apiagent.TypeSnapshot, r.handleSnapshot)
	r.client.On(apiagent.TypeConfigPush, r.handleConfigPush)
	r.client.On(apiagent.TypeNodeConfigPush, r.handleConfigPush)
	r.client.On(apiagent.TypeUsersPush, r.handleUsersPush)
	r.client.On(apiagent.TypeNodeSetEnabled, r.handleNodeSetEnabled)
	r.client.On(apiagent.TypeNodeReload, r.handleNodeReload)
	r.client.On(apiagent.TypeNodeRestart, r.handleNodeRestart)
	r.client.On(apiagent.TypeCommand, r.handleCommand)
	r.client.On(apiagent.TypePolicy, r.handlePolicy)
	r.client.On(apiagent.TypeMachineMode, r.handleMachineMode)
	r.client.On(apiagent.TypeLogLevel, r.handleLogLevel)
	r.client.On(apiagent.TypeUserKick, r.handleUserKick)
	r.client.On(apiagent.TypeUserBan, r.handleUserBan)
	r.client.On(apiagent.TypeUserLimits, r.handleUserLimits)
	r.client.On(apiagent.TypeQueryStatus, r.handleQueryStatus)
	r.client.On(apiagent.TypeCertPush, r.handleNoopConfig)
	r.client.On(apiagent.TypeDNSPush, r.handleNoopConfig)
	r.client.On(apiagent.TypeDNSOverride, r.handleNoopConfig)
	r.client.On(apiagent.TypeLogSubscribe, r.handleIgnore)
	r.client.On(apiagent.TypeLogUnsubscribe, r.handleIgnore)
	r.client.On(apiagent.TypeQueryMetrics, r.handleQueryMetrics)
}

func (r *Runtime) checkRevision(frame apiagent.Frame, base, next int64) bool {
	ok, code, msg := r.client.CheckAndBeginApply(base, next)
	if ok {
		return true
	}
	if frame.ID != "" {
		_ = r.client.Nack(frame.ID, code, msg, r.client.Revision().Get())
	}
	return false
}

func (r *Runtime) finishOK(frame apiagent.Frame, rev int64) error {
	if rev > 0 {
		r.client.CommitRevision(rev)
	}
	if frame.ID != "" {
		return r.client.Ack(frame.ID, rev)
	}
	return nil
}

func (r *Runtime) finishErr(frame apiagent.Frame, err error) error {
	if frame.ID != "" {
		_ = r.client.Nack(frame.ID, apiagent.ErrApplyFailed, err.Error(), r.client.Revision().Get())
	}
	return err
}

func (r *Runtime) handleSnapshot(frame apiagent.Frame) error {
	var p apiagent.SnapshotPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	// snapshot carries authoritative revision; align local
	r.mu.Lock()
	r.mode = p.Machine.Mode
	if r.mode == "" {
		r.mode = "normal"
	}
	r.baseConfig = p.BaseConfig
	r.mu.Unlock()

	if err := r.applyFullSnapshot(p); err != nil {
		return r.finishErr(frame, err)
	}
	r.client.CommitRevision(p.ConfigRevision)
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleConfigPush(frame apiagent.Frame) error {
	var p apiagent.ConfigPushPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	for _, n := range p.Nodes {
		if err := r.upsertNode(n); err != nil {
			return r.finishErr(frame, err)
		}
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleUsersPush(frame apiagent.Frame) error {
	var p apiagent.UsersPushPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	for _, n := range p.Nodes {
		if err := r.applyUsersPush(n); err != nil {
			return r.finishErr(frame, err)
		}
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleNodeSetEnabled(frame apiagent.Frame) error {
	var p apiagent.NodeSetEnabledPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	for _, item := range p.Nodes {
		if err := r.setNodeEnabled(item.ID, item.Enabled); err != nil {
			return r.finishErr(frame, err)
		}
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleNodeReload(frame apiagent.Frame) error {
	var p apiagent.NodeIDsPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	for _, id := range p.NodeIDs {
		if err := r.reloadNode(id); err != nil {
			return r.finishErr(frame, err)
		}
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleNodeRestart(frame apiagent.Frame) error {
	return r.handleNodeReload(frame)
}

func (r *Runtime) handleCommand(frame apiagent.Frame) error {
	var p apiagent.CommandPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	switch p.Action {
	case "restart_data_plane", "restart_full":
		if r.onCoreRestart != nil {
			if err := r.onCoreRestart(); err != nil {
				return r.finishErr(frame, err)
			}
			if err := r.reattachAll(); err != nil {
				return r.finishErr(frame, err)
			}
		}
	case "reload_cert":
		// cert apply is best-effort noop for now
	default:
		return r.finishErr(frame, fmt.Errorf("unsupported command action: %s", p.Action))
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handlePolicy(frame apiagent.Frame) error {
	var p apiagent.PolicyPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleMachineMode(frame apiagent.Frame) error {
	var p apiagent.MachineModePayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	r.mu.Lock()
	r.mode = p.Mode
	r.mu.Unlock()
	log.WithField("mode", p.Mode).Info("agent machine mode updated")
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleLogLevel(frame apiagent.Frame) error {
	var p apiagent.LogLevelPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	if !r.checkRevision(frame, p.BaseRevision, p.ConfigRevision) {
		return nil
	}
	switch p.Level {
	case "debug":
		log.SetLevel(log.DebugLevel)
	case "info":
		log.SetLevel(log.InfoLevel)
	case "warn", "warning":
		log.SetLevel(log.WarnLevel)
	case "error":
		log.SetLevel(log.ErrorLevel)
	}
	return r.finishOK(frame, p.ConfigRevision)
}

func (r *Runtime) handleUserKick(frame apiagent.Frame) error {
	var p apiagent.UserKickPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	// Best-effort: current limiter has no explicit kick API beyond device limits.
	log.WithFields(log.Fields{"users": p.UserIDs, "nodes": p.NodeIDs}).Info("agent user_kick received")
	if frame.ID != "" {
		return r.client.Ack(frame.ID, 0)
	}
	return nil
}

func (r *Runtime) handleUserBan(frame apiagent.Frame) error {
	var p apiagent.UserBanPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	for _, u := range p.Users {
		if u.Banned {
			_ = r.removeUserEverywhere(u.ID)
		}
	}
	if frame.ID != "" {
		return r.client.Ack(frame.ID, 0)
	}
	return nil
}

func (r *Runtime) handleUserLimits(frame apiagent.Frame) error {
	var p apiagent.UserLimitsPayload
	if err := frame.DecodePayload(&p); err != nil {
		return r.finishErr(frame, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, n := range r.nodes {
		if len(p.NodeIDs) > 0 && !containsInt(p.NodeIDs, id) {
			continue
		}
		changed := false
		for i := range n.users {
			for _, lim := range p.Users {
				if n.users[i].Id == lim.ID {
					n.users[i].SpeedLimit = lim.SpeedLimit
					n.users[i].DeviceLimit = lim.DeviceLimit
					changed = true
				}
			}
		}
		if changed && n.limiter != nil {
			n.limiter.UpdateUser(n.tag, n.users, nil)
		}
	}
	if frame.ID != "" {
		return r.client.Ack(frame.ID, 0)
	}
	return nil
}

func (r *Runtime) handleQueryStatus(frame apiagent.Frame) error {
	r.mu.Lock()
	mode := r.mode
	coreType := ""
	if r.core != nil {
		coreType = r.core.Type()
	}
	r.mu.Unlock()
	payload := apiagent.StatusReportPayload{
		UptimeSec:    int64(time.Since(r.startedAt).Seconds()),
		AgentVersion: os.Getenv("V2BX_VERSION"),
		Kernel: apiagent.KernelStatus{
			Name:    coreType,
			Running: r.core != nil,
		},
		Process: apiagent.ProcessStatus{
			PID: os.Getpid(),
		},
		Mode:            mode,
		AppliedRevision: r.client.Revision().Get(),
	}
	if payload.AgentVersion == "" {
		payload.AgentVersion = "V2bX-agent"
	}
	f, err := apiagent.NewReportFrame(apiagent.TypeStatusReport, frame.ID, payload)
	if err != nil {
		return err
	}
	if err := r.client.Send(f); err != nil {
		return err
	}
	if frame.ID != "" {
		_ = r.client.Ack(frame.ID, 0)
	}
	return nil
}

func (r *Runtime) handleQueryMetrics(frame apiagent.Frame) error {
	payload := map[string]any{
		"machine": map[string]any{},
		"nodes":   map[string]any{},
	}
	f, err := apiagent.NewReportFrame(apiagent.TypeMetricsReport, frame.ID, payload)
	if err != nil {
		return err
	}
	if err := r.client.Send(f); err != nil {
		return err
	}
	if frame.ID != "" {
		_ = r.client.Ack(frame.ID, 0)
	}
	return nil
}

func (r *Runtime) handleNoopConfig(frame apiagent.Frame) error {
	var rev apiagent.RevisionPayload
	_ = frame.DecodePayload(&rev)
	if apiagent.IsConfigType(frame.Type) {
		if !r.checkRevision(frame, rev.BaseRevision, rev.ConfigRevision) {
			return nil
		}
		return r.finishOK(frame, rev.ConfigRevision)
	}
	if frame.ID != "" {
		return r.client.Ack(frame.ID, 0)
	}
	return nil
}

func (r *Runtime) handleIgnore(frame apiagent.Frame) error {
	if frame.ID != "" {
		return r.client.Ack(frame.ID, 0)
	}
	return nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func nodeTag(n apiagent.NodeSnapshot) string {
	if n.Name != "" {
		return n.Name
	}
	return fmt.Sprintf("agent-%s-%d", n.Type, n.ID)
}

func (r *Runtime) ReportTraffic(nodeID int, items []panel.UserTraffic) error {
	if len(items) == 0 {
		return nil
	}
	nodeMap := make(map[string][]int64, len(items))
	for _, it := range items {
		nodeMap[strconv.Itoa(it.UID)] = []int64{it.Upload, it.Download}
	}
	payload := map[string]any{
		"nodes": map[string]any{
			strconv.Itoa(nodeID): nodeMap,
		},
	}
	f, err := apiagent.NewReportFrame(apiagent.TypeTraffic, "", payload)
	if err != nil {
		return err
	}
	return r.client.Send(f)
}

// ReportUserAlive reports per-user online IPs (panel type user_alive).
func (r *Runtime) ReportUserAlive(nodeID int, online map[int][]string) error {
	if len(online) == 0 {
		return nil
	}
	inner := make(map[string][]string, len(online))
	for uid, ips := range online {
		inner[strconv.Itoa(uid)] = ips
	}
	payload := map[string]any{
		"nodes": map[string]any{
			strconv.Itoa(nodeID): inner,
		},
	}
	f, err := apiagent.NewReportFrame(apiagent.TypeUserAlive, "", payload)
	if err != nil {
		return err
	}
	return r.client.Send(f)
}

// ReportAlive keeps the old name as an alias for user online reporting.
func (r *Runtime) ReportAlive(nodeID int, online map[int][]string) error {
	return r.ReportUserAlive(nodeID, online)
}

// ReportMachineAlive sends host cpu/mem/bandwidth to the panel (type alive).
func (r *Runtime) ReportMachineAlive() error {
	r.mu.Lock()
	idle := r.mode == "drain" || r.mode == "maintenance"
	ver := r.agentVersion
	r.mu.Unlock()
	if r.sys == nil {
		r.sys = newSysSampler()
	}
	metrics := r.sys.Snapshot(ver, idle)
	f, err := apiagent.NewReportFrame(apiagent.TypeAlive, "", metrics)
	if err != nil {
		return err
	}
	return r.client.Send(f)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
