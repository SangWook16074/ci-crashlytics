// Package collector samples system, cgroup and per-process memory and
// persists it both locally and as rotating artifact checkpoints so that the
// data survives the death of the runner.
package collector

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SangWook16074/ci-crashlytics/internal/artifact"
	"github.com/SangWook16074/ci-crashlytics/internal/model"
	"github.com/SangWook16074/ci-crashlytics/internal/procfs"
)

var Version = "0.1.0-dev"

type Config struct {
	Dir                string
	Interval           time.Duration
	TopN               int
	MaxSamples         int // ring buffer size kept in checkpoints
	CheckpointInterval time.Duration
	PressureCheckpoint time.Duration // used when memory pressure is high
	WarnPct            float64       // pressure threshold (percent used)
	ArtifactPrefix     string
	RetentionDays      int
	Upload             bool
	KernelLog          string // auto | dmesg | sudo | off
	FS                 procfs.FS
	Getenv             func(string) string
}

func (c *Config) defaults() {
	if c.Interval <= 0 {
		c.Interval = 2 * time.Second
	}
	if c.TopN <= 0 {
		c.TopN = 10
	}
	if c.MaxSamples <= 0 {
		c.MaxSamples = 900
	}
	if c.CheckpointInterval <= 0 {
		c.CheckpointInterval = 15 * time.Second
	}
	if c.PressureCheckpoint <= 0 {
		c.PressureCheckpoint = 4 * time.Second
	}
	if c.WarnPct <= 0 {
		c.WarnPct = 85
	}
	if c.ArtifactPrefix == "" {
		c.ArtifactPrefix = "ci-crashlytics"
	}
	if c.FS.Proc == "" {
		c.FS = procfs.Default()
	}
	if c.Getenv == nil {
		c.Getenv = os.Getenv
	}
	if c.KernelLog == "" {
		c.KernelLog = "auto"
	}
}

type Collector struct {
	cfg     Config
	log     *log.Logger
	session model.Session
	cgPath  string

	mu        sync.Mutex
	ring      []model.Sample
	events    []model.Event
	seenOOM   map[string]bool
	seq       int64
	lastOOM   *uint64
	lastCgK   uint64
	prevTop   []model.Proc
	upl       *artifact.Client
	uploading atomic.Bool
	slot      int
	ckptSeq   int64
	samplesF  *os.File
	samplesN  int64
}

func New(cfg Config) (*Collector, error) {
	cfg.defaults()
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	lf, err := os.OpenFile(filepath.Join(cfg.Dir, "collector.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	c := &Collector{cfg: cfg, log: log.New(lf, "", log.LstdFlags|log.LUTC), seenOOM: map[string]bool{}}
	c.initSession()
	return c, nil
}

func (c *Collector) initSession() {
	fs, env := c.cfg.FS, c.cfg.Getenv
	s := model.Session{
		SchemaVersion: model.SchemaVersion, CollectorVersion: Version, StartedAt: time.Now().UTC(),
		IntervalMS: c.cfg.Interval.Milliseconds(), NumCPU: runtime.NumCPU(), CollectorPID: os.Getpid(),
		GitHub: model.GitHubEnv{
			Repository: env("GITHUB_REPOSITORY"), RunID: env("GITHUB_RUN_ID"), RunAttempt: env("GITHUB_RUN_ATTEMPT"),
			Workflow: env("GITHUB_WORKFLOW"), Job: env("GITHUB_JOB"), RunnerName: env("RUNNER_NAME"),
			RunnerOS: env("RUNNER_OS"), RunnerArch: env("RUNNER_ARCH"),
		},
	}
	s.Hostname, _ = os.Hostname()
	if b, err := os.ReadFile(filepath.Join(fs.Proc, "sys/kernel/osrelease")); err == nil {
		s.Kernel = strings.TrimSpace(string(b))
	}
	if mi, err := fs.MemInfo(); err == nil {
		s.MemTotalKB = mi.TotalKB
	}
	if _, err := fs.PSI(); err == nil {
		s.Capabilities.PSI = true
	}
	if v, err := fs.VMStatOOMKill(); err == nil {
		s.Capabilities.VMStatOOMKill = true
		c.lastOOM = &v
	}
	ver, path, err := fs.CgroupPath("self")
	if err == nil {
		s.CgroupVersion = ver
		if ver == 2 {
			if p, ok := fs.FindMemoryCgroup(path); ok {
				c.cgPath, s.CgroupPath, s.Capabilities.CgroupMemory = p, p, true
				if cg, err := fs.CgroupMem(p); err == nil {
					c.lastCgK = cg.Events.OOMKill
				}
			}
		}
	}
	s.Capabilities.KernelLog = c.probeKernelLog()
	if c.cfg.Upload {
		cl, err := artifact.FromEnv(env)
		if err != nil {
			s.Capabilities.ArtifactUploadR = err.Error()
		} else {
			c.upl = cl
			s.Capabilities.ArtifactUpload = true
		}
	} else {
		s.Capabilities.ArtifactUploadR = "disabled"
	}
	s.Capabilities.OOMScoreAdjSet = readInt(filepath.Join(fs.Proc, "self/oom_score_adj")) < 0
	c.session = s
}

func readInt(p string) int {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	var n int
	fmt.Sscan(strings.TrimSpace(string(b)), &n)
	return n
}

// probeKernelLog decides how (if at all) we can read the kernel ring buffer.
func (c *Collector) probeKernelLog() string {
	switch c.cfg.KernelLog {
	case "off":
		return "none"
	case "dmesg", "sudo":
		return map[string]string{"dmesg": "dmesg", "sudo": "sudo-dmesg"}[c.cfg.KernelLog]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, "dmesg", "-k").Run() == nil {
		return "dmesg"
	}
	if exec.CommandContext(ctx, "sudo", "-n", "dmesg", "-k").Run() == nil {
		return "sudo-dmesg"
	}
	return "none"
}

func (c *Collector) readKernelLog() string {
	var cmd []string
	switch c.session.Capabilities.KernelLog {
	case "dmesg":
		cmd = []string{"dmesg", "-k"}
	case "sudo-dmesg":
		cmd = []string{"sudo", "-n", "dmesg", "-k"}
	default:
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, cmd[0], cmd[1:]...).Output()
	if err != nil {
		c.log.Printf("kernel log read failed: %v", err)
	}
	return string(out)
}

func (c *Collector) addEvent(e model.Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	if len(c.events) > 2000 { // bounded
		c.events = c.events[len(c.events)-2000:]
	}
	c.mu.Unlock()
}

func (c *Collector) checkKernelLog() {
	for _, k := range procfs.ParseKernelOOM(c.readKernelLog()) {
		if c.seenOOM[k.Raw] {
			continue
		}
		c.seenOOM[k.Raw] = true
		c.addEvent(model.Event{T: time.Now().UTC(), Type: model.EventKernelOOM, Name: k.Name, Message: k.Raw, Fields: map[string]string{
			"pid": k.PID, "scope": k.Scope, "constraint": k.Constraint, "memcg": k.MemCG, "anon_rss_kb": k.AnonRSSKB,
			"invoker": k.Invoker, "uptime": k.Uptime,
		}})
	}
}

// Sample takes one observation.
func (c *Collector) Sample() model.Sample {
	fs := c.cfg.FS
	s := model.Sample{T: time.Now().UTC()}
	c.seq++
	s.Seq = c.seq
	if mi, err := fs.MemInfo(); err == nil {
		s.Mem = mi
	}
	if c.session.Capabilities.PSI {
		s.PSI, _ = fs.PSI()
	}
	if c.cgPath != "" {
		s.Cgroup, _ = fs.CgroupMem(c.cgPath)
	}
	if c.session.Capabilities.VMStatOOMKill {
		if v, err := fs.VMStatOOMKill(); err == nil {
			s.OOMKill = &v
		}
	}
	s.Load1 = fs.Load1()
	procs := c.readProcs(&s)
	s.Procs = procs
	rss, ticks := fs.Self()
	s.CollectorRSSKB, s.CollectorCPUms = rss, ticks*10 // CLK_TCK=100 on Linux
	return s
}

func (c *Collector) readProcs(s *model.Sample) []model.Proc {
	fs := c.cfg.FS
	pids, err := fs.PIDs()
	if err != nil {
		return nil
	}
	all := make([]procfs.ProcStat, 0, len(pids))
	for _, p := range pids {
		ps, err := fs.ReadProcLight(p)
		if err != nil {
			continue // vanished
		}
		s.ProcCount++
		s.RSSSumKB += ps.RSSKB
		if ps.RSSKB > 0 {
			all = append(all, ps)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].RSSKB > all[j].RSSKB })
	if len(all) > c.cfg.TopN {
		all = all[:c.cfg.TopN]
	}
	out := make([]model.Proc, 0, len(all))
	for _, ps := range all {
		fs.ReadOOM(&ps)
		cmd, kind, heap := Summarize(ps.Comm, fs.Cmdline(fmt.Sprint(ps.PID)))
		if ps.PID == os.Getpid() {
			kind = "self"
		} else if kind == "self" {
			kind = "wrapper" // another ci-crashlytics process (`run`)
		}
		out = append(out, model.Proc{PID: ps.PID, PPID: ps.PPID, Name: ps.Comm, Cmd: cmd, Kind: kind, RSSKB: ps.RSSKB,
			OOMScore: ps.OOMScore, OOMScoreAdj: ps.OOMScoreAdj, HeapMax: heap})
	}
	return out
}

func (c *Collector) pressured(s model.Sample) bool {
	if s.Mem.UsedPct() >= c.cfg.WarnPct {
		return true
	}
	if s.Cgroup != nil && s.Cgroup.MaxBytes > 0 && s.Cgroup.UsedPct() >= c.cfg.WarnPct {
		return true
	}
	return s.PSI != nil && s.PSI.SomeAvg10 >= 10
}

func (c *Collector) record(s model.Sample) {
	// OOM counters moved -> fetch kernel log for victim details.
	oomMoved := false
	if s.OOMKill != nil && c.lastOOM != nil && *s.OOMKill > *c.lastOOM {
		oomMoved = true
	}
	if s.OOMKill != nil {
		v := *s.OOMKill
		c.lastOOM = &v
	}
	if s.Cgroup != nil && s.Cgroup.Events.OOMKill > c.lastCgK {
		oomMoved = true
		c.lastCgK = s.Cgroup.Events.OOMKill
	}
	if oomMoved {
		c.checkKernelLog()
	}
	// Top consumers that vanished since last sample.
	for i, p := range c.prevTop {
		if i >= 3 {
			break
		}
		if _, err := os.Stat(filepath.Join(c.cfg.FS.Proc, fmt.Sprint(p.PID))); os.IsNotExist(err) {
			c.addEvent(model.Event{T: s.T, Type: model.EventPIDVanished, PID: p.PID, Name: p.Name,
				Fields: map[string]string{"last_rss_kb": fmt.Sprint(p.RSSKB), "kind": p.Kind, "oom_moved": fmt.Sprint(oomMoved)}})
		}
	}
	c.prevTop = s.Procs
	c.mu.Lock()
	c.ring = append(c.ring, s)
	if len(c.ring) > c.cfg.MaxSamples {
		c.ring = c.ring[len(c.ring)-c.cfg.MaxSamples:]
	}
	c.mu.Unlock()
	c.appendLocal(s)
}

const localCap = 32 << 20 // bounded local storage

func (c *Collector) appendLocal(s model.Sample) {
	if c.samplesF == nil {
		f, err := os.OpenFile(filepath.Join(c.cfg.Dir, "samples.ndjson"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		c.samplesF = f
	}
	if c.samplesN > localCap {
		return
	}
	b, _ := json.Marshal(s)
	n, _ := c.samplesF.Write(append(b, '\n'))
	c.samplesN += int64(n)
}

// Run samples until ctx is cancelled, then writes a final checkpoint.
func (c *Collector) Run(ctx context.Context) error {
	if err := writeJSON(filepath.Join(c.cfg.Dir, "session.json"), c.session); err != nil {
		return err
	}
	c.log.Printf("started pid=%d interval=%s upload=%v (%s) kernel_log=%s cgroup=%q",
		os.Getpid(), c.cfg.Interval, c.session.Capabilities.ArtifactUpload, c.session.Capabilities.ArtifactUploadR,
		c.session.Capabilities.KernelLog, c.cgPath)
	t := time.NewTicker(c.cfg.Interval)
	defer t.Stop()
	lastCkpt := time.Time{}
	for {
		s := c.Sample()
		c.record(s)
		every := c.cfg.CheckpointInterval
		if c.pressured(s) {
			every = c.cfg.PressureCheckpoint
		}
		if time.Since(lastCkpt) >= every && !c.uploading.Load() {
			lastCkpt = time.Now()
			c.uploading.Store(true)
			go func() {
				defer c.uploading.Store(false)
				c.checkpoint(ctx, false)
			}()
		}
		select {
		case <-ctx.Done():
			return c.stop()
		case <-t.C:
		}
	}
}

func (c *Collector) stop() error {
	s := c.Sample()
	c.record(s)
	c.checkKernelLog() // last chance to capture OOM records
	c.addEvent(model.Event{T: time.Now().UTC(), Type: model.EventStop})
	// wait for an in-flight upload (bounded)
	deadline := time.Now().Add(15 * time.Second)
	for c.uploading.Load() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c.checkpoint(ctx, true)
	if c.samplesF != nil {
		c.samplesF.Close()
	}
	return os.WriteFile(filepath.Join(c.cfg.Dir, "final.done"), []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600)
}

// Bundle builds the checkpoint zip: session, samples ring, events, wrapper events.
func (c *Collector) Bundle(final bool, slot string) ([]byte, model.Checkpoint, error) {
	c.mu.Lock()
	ring := append([]model.Sample(nil), c.ring...)
	events := append([]model.Event(nil), c.events...)
	c.mu.Unlock()
	c.ckptSeq++
	ck := model.Checkpoint{Seq: c.ckptSeq, WrittenAt: time.Now().UTC(), Final: final, Slot: slot, Samples: len(ring)}
	if len(ring) > 0 {
		ck.LastSample = ring[len(ring)-1].T
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, write func(io.Writer) error) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		return write(w)
	}
	enc := func(v any) func(io.Writer) error {
		return func(w io.Writer) error { return json.NewEncoder(w).Encode(v) }
	}
	nd := func(n int, item func(i int) any) func(io.Writer) error {
		return func(w io.Writer) error {
			e := json.NewEncoder(w)
			for i := 0; i < n; i++ {
				if err := e.Encode(item(i)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	err := firstErr(
		add("checkpoint.json", enc(ck)),
		add("session.json", enc(c.session)),
		add("samples.ndjson", nd(len(ring), func(i int) any { return ring[i] })),
		add("events.ndjson", nd(len(events), func(i int) any { return events[i] })),
		add("wrapper-events.ndjson", func(w io.Writer) error {
			b, err := os.ReadFile(filepath.Join(c.cfg.Dir, "wrapper-events.ndjson"))
			if err == nil {
				if len(b) > 4<<20 {
					b = b[len(b)-4<<20:]
				}
				_, err = w.Write(b)
				return err
			}
			return nil
		}),
	)
	if err == nil {
		err = zw.Close()
	}
	return buf.Bytes(), ck, err
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

var reName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// ArtifactName is deterministic per job and slot. Analyzer matches the
// prefix and reads session.json inside to map it to a job.
func (c *Collector) ArtifactName(slot string) string {
	job := reName.ReplaceAllString(c.session.GitHub.Job, "_")
	if len(job) > 40 {
		job = job[:40]
	}
	id := c.session.GitHub.RunnerName
	if c.upl != nil {
		id = c.upl.JobID
	}
	h := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s-%s-%s-%s", c.cfg.ArtifactPrefix, job, hex.EncodeToString(h[:4]), slot)
}

// checkpoint writes the bundle locally and, if enabled, uploads it to the
// next A/B slot: delete slot -> create -> upload -> finalize. The other slot
// always holds the previous complete checkpoint, so there is no window with
// zero readable checkpoints.
func (c *Collector) checkpoint(ctx context.Context, final bool) {
	slot := []string{"a", "b"}[c.slot%2]
	zipb, ck, err := c.Bundle(final, slot)
	if err != nil {
		c.log.Printf("bundle: %v", err)
		return
	}
	_ = os.WriteFile(filepath.Join(c.cfg.Dir, "checkpoint.zip"), zipb, 0o600)
	if c.upl == nil {
		return
	}
	name := c.ArtifactName(slot)
	start := time.Now()
	uctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if !final {
		uctx, cancel = context.WithTimeout(context.Background(), 25*time.Second) // ctx may already be cancelled during stop
		defer cancel()
	}
	if err := c.upl.Delete(uctx, name); err != nil {
		c.log.Printf("delete %s: %v", name, err)
	}
	id, err := c.upl.Upload(uctx, name, zipb, c.cfg.RetentionDays)
	if err != nil {
		c.log.Printf("upload %s seq=%d: %v", name, ck.Seq, err)
		c.addEvent(model.Event{T: time.Now().UTC(), Type: model.EventCollectorErr, Message: "checkpoint upload failed: " + err.Error()})
		return
	}
	c.slot++
	c.log.Printf("checkpoint %s seq=%d bytes=%d samples=%d final=%v id=%s took=%s", name, ck.Seq, len(zipb), ck.Samples, final, id, time.Since(start).Round(time.Millisecond))
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}
