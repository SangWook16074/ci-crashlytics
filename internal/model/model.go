// Package model defines the on-disk / on-wire data format shared by the
// collector and the analyzer. The format is versioned via SchemaVersion.
package model

import "time"

const SchemaVersion = 1

// Session is written once when the collector starts.
type Session struct {
	SchemaVersion    int          `json:"schema_version"`
	CollectorVersion string       `json:"collector_version"`
	StartedAt        time.Time    `json:"started_at"`
	IntervalMS       int64        `json:"interval_ms"`
	Hostname         string       `json:"hostname,omitempty"`
	Kernel           string       `json:"kernel,omitempty"`
	CgroupVersion    int          `json:"cgroup_version"` // 0 unknown, 1, 2
	CgroupPath       string       `json:"cgroup_path,omitempty"`
	MemTotalKB       uint64       `json:"mem_total_kb"`
	NumCPU           int          `json:"num_cpu"`
	CollectorPID     int          `json:"collector_pid"`
	Capabilities     Capabilities `json:"capabilities"`
	GitHub           GitHubEnv    `json:"github"`
}

// Capabilities records which data sources were readable. The analyzer uses
// this to state limitations instead of guessing.
type Capabilities struct {
	PSI             bool   `json:"psi"`
	CgroupMemory    bool   `json:"cgroup_memory"`
	VMStatOOMKill   bool   `json:"vmstat_oom_kill"`
	KernelLog       string `json:"kernel_log"` // "dmesg", "sudo-dmesg", "none"
	OOMScoreAdjSet  bool   `json:"oom_score_adj_set"`
	ArtifactUpload  bool   `json:"artifact_upload"`
	ArtifactUploadR string `json:"artifact_upload_reason,omitempty"`
}

// GitHubEnv holds non-secret identifiers taken from the runner environment.
type GitHubEnv struct {
	Repository string `json:"repository,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	RunAttempt string `json:"run_attempt,omitempty"`
	Workflow   string `json:"workflow,omitempty"`
	Job        string `json:"job,omitempty"`
	RunnerName string `json:"runner_name,omitempty"`
	RunnerOS   string `json:"runner_os,omitempty"`
	RunnerArch string `json:"runner_arch,omitempty"`
}

type MemInfo struct {
	TotalKB     uint64 `json:"total_kb"`
	AvailableKB uint64 `json:"available_kb"`
	FreeKB      uint64 `json:"free_kb"`
	SwapTotalKB uint64 `json:"swap_total_kb"`
	SwapFreeKB  uint64 `json:"swap_free_kb"`
	ShmemKB     uint64 `json:"shmem_kb"`
}

// UsedPct returns (total-available)/total in percent.
func (m MemInfo) UsedPct() float64 {
	if m.TotalKB == 0 {
		return 0
	}
	return float64(m.TotalKB-min(m.AvailableKB, m.TotalKB)) * 100 / float64(m.TotalKB)
}

type PSI struct {
	SomeAvg10 float64 `json:"some_avg10"`
	FullAvg10 float64 `json:"full_avg10"`
	SomeTotal uint64  `json:"some_total_us"`
	FullTotal uint64  `json:"full_total_us"`
}

type CgroupEvents struct {
	Low     uint64 `json:"low"`
	High    uint64 `json:"high"`
	Max     uint64 `json:"max"`
	OOM     uint64 `json:"oom"`
	OOMKill uint64 `json:"oom_kill"`
}

type Cgroup struct {
	CurrentBytes uint64       `json:"current_bytes"`
	MaxBytes     uint64       `json:"max_bytes"` // 0 = unlimited ("max")
	SwapCurrent  uint64       `json:"swap_current_bytes,omitempty"`
	Events       CgroupEvents `json:"events"`
	AnonBytes    uint64       `json:"anon_bytes,omitempty"`
	FileBytes    uint64       `json:"file_bytes,omitempty"`
}

func (c *Cgroup) UsedPct() float64 {
	if c == nil || c.MaxBytes == 0 {
		return 0
	}
	return float64(c.CurrentBytes) * 100 / float64(c.MaxBytes)
}

type Proc struct {
	PID         int    `json:"pid"`
	PPID        int    `json:"ppid"`
	Name        string `json:"name"`          // /proc/pid/comm
	Cmd         string `json:"cmd,omitempty"` // redacted summary, never raw argv
	Kind        string `json:"kind,omitempty"`
	RSSKB       uint64 `json:"rss_kb"`
	OOMScore    int    `json:"oom_score"`
	OOMScoreAdj int    `json:"oom_score_adj"`
	HeapMax     string `json:"heap_max,omitempty"` // -Xmx / --max-old-space-size if present
}

// Sample is one observation. Processes are limited to the top N by RSS.
type Sample struct {
	Seq       int64     `json:"seq"`
	T         time.Time `json:"t"`
	Mem       MemInfo   `json:"mem"`
	PSI       *PSI      `json:"psi,omitempty"`
	Cgroup    *Cgroup   `json:"cgroup,omitempty"`
	OOMKill   *uint64   `json:"vmstat_oom_kill,omitempty"` // /proc/vmstat oom_kill (host-wide)
	Load1     float64   `json:"load1"`
	ProcCount int       `json:"proc_count"`
	RSSSumKB  uint64    `json:"rss_sum_kb"` // sum over ALL processes; over-counts shared pages
	Procs     []Proc    `json:"procs"`
	// CollectorRSSKB / CollectorCPUms track the tool's own overhead.
	CollectorRSSKB uint64 `json:"collector_rss_kb"`
	CollectorCPUms uint64 `json:"collector_cpu_ms"`
}

// Event types.
const (
	EventKernelOOM    = "kernel_oom_kill"   // parsed from kernel log
	EventProcessExit  = "process_exit"      // from `ci-crashlytics run`
	EventOutputMatch  = "output_match"      // OOM-like text in wrapped output
	EventPIDVanished  = "top_pid_vanished"  // a top consumer disappeared between samples
	EventCollectorErr = "collector_error"   // tool problem, not build problem
	EventStop         = "collector_stopped" // graceful stop marker
)

type Event struct {
	T       time.Time         `json:"t"`
	Type    string            `json:"type"`
	PID     int               `json:"pid,omitempty"`
	Name    string            `json:"name,omitempty"`
	Message string            `json:"message,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// Checkpoint is the metadata file included in every uploaded checkpoint.
type Checkpoint struct {
	Seq        int64     `json:"seq"`
	WrittenAt  time.Time `json:"written_at"`
	LastSample time.Time `json:"last_sample"`
	Final      bool      `json:"final"`
	Slot       string    `json:"slot"`
	Samples    int       `json:"samples"`
}
