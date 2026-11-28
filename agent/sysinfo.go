package agent

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MachineMetrics is the alive payload shape expected by the panel.
type MachineMetrics struct {
	CPU          float64        `json:"cpu"`
	Mem          MemStat        `json:"mem"`
	Swap         MemStat        `json:"swap"`
	Disk         MemStat        `json:"disk,omitempty"`
	Net          NetStat        `json:"net"`
	UptimeSec    int64          `json:"uptime_sec"`
	Idle         bool           `json:"idle"`
	AgentVersion string         `json:"agent_version,omitempty"`
	PublicIP     string         `json:"public_ip,omitempty"`
}

type MemStat struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

type NetStat struct {
	InSpeed  uint64 `json:"in_speed"`  // bytes/sec
	OutSpeed uint64 `json:"out_speed"` // bytes/sec
}

type sysSampler struct {
	mu       sync.Mutex
	prevCPU  cpuSample
	prevNet  netSample
	hasCPU   bool
	hasNet   bool
	started  time.Time
}

type cpuSample struct {
	total uint64
	idle  uint64
	at    time.Time
}

type netSample struct {
	rx uint64
	tx uint64
	at time.Time
}

func newSysSampler() *sysSampler {
	return &sysSampler{started: time.Now()}
}

func (s *sysSampler) Snapshot(agentVersion string, idle bool) MachineMetrics {
	m := MachineMetrics{
		UptimeSec:    int64(time.Since(s.started).Seconds()),
		Idle:         idle,
		AgentVersion: agentVersion,
	}
	m.Mem, m.Swap = readMem()
	m.CPU = s.sampleCPU()
	m.Net = s.sampleNet()
	return m
}

func (s *sysSampler) sampleCPU() float64 {
	cur, ok := readCPU()
	if !ok {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasCPU {
		s.prevCPU = cur
		s.hasCPU = true
		return 0
	}
	dtTotal := float64(cur.total - s.prevCPU.total)
	dtIdle := float64(cur.idle - s.prevCPU.idle)
	s.prevCPU = cur
	if dtTotal <= 0 {
		return 0
	}
	usage := (1 - dtIdle/dtTotal) * 100
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}
	return usage
}

func (s *sysSampler) sampleNet() NetStat {
	cur, ok := readNet()
	if !ok {
		return NetStat{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasNet {
		s.prevNet = cur
		s.hasNet = true
		return NetStat{}
	}
	dt := cur.at.Sub(s.prevNet.at).Seconds()
	prev := s.prevNet
	s.prevNet = cur
	if dt <= 0 {
		return NetStat{}
	}
	var inSp, outSp uint64
	if cur.rx >= prev.rx {
		inSp = uint64(float64(cur.rx-prev.rx) / dt)
	}
	if cur.tx >= prev.tx {
		outSp = uint64(float64(cur.tx-prev.tx) / dt)
	}
	return NetStat{InSpeed: inSp, OutSpeed: outSp}
}

func readMem() (mem MemStat, swap MemStat) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	var memTotal, memAvail, swapTotal, swapFree uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		v *= 1024 // kB → bytes
		switch fields[0] {
		case "MemTotal:":
			memTotal = v
		case "MemAvailable:":
			memAvail = v
		case "SwapTotal:":
			swapTotal = v
		case "SwapFree:":
			swapFree = v
		}
	}
	mem.Total = memTotal
	if memTotal >= memAvail {
		mem.Used = memTotal - memAvail
	}
	swap.Total = swapTotal
	if swapTotal >= swapFree {
		swap.Used = swapTotal - swapFree
	}
	return
}

func readCPU() (cpuSample, bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuSample{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return cpuSample{}, false
	}
	fields := strings.Fields(sc.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuSample{}, false
	}
	var vals []uint64
	for _, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return cpuSample{}, false
		}
		vals = append(vals, v)
	}
	var total uint64
	for _, v := range vals {
		total += v
	}
	idle := vals[3]
	if len(vals) > 4 {
		idle += vals[4] // iowait
	}
	return cpuSample{total: total, idle: idle, at: time.Now()}, true
}

func readNet() (netSample, bool) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return netSample{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	// skip headers
	if sc.Scan() {
		_ = sc.Text()
	}
	if sc.Scan() {
		_ = sc.Text()
	}
	var rx, tx uint64
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if name == "lo" || strings.HasPrefix(name, "docker") ||
			strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "br-") ||
			strings.HasPrefix(name, "virbr") {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 9 {
			continue
		}
		r, err1 := strconv.ParseUint(fields[0], 10, 64)
		t, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		rx += r
		tx += t
	}
	return netSample{rx: rx, tx: tx, at: time.Now()}, true
}
