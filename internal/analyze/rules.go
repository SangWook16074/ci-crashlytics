// Package analyze turns collected evidence into a diagnosis. It is a small,
// deterministic rule engine: every conclusion carries the evidence it used and
// the limitations that apply. It never upgrades confidence without a direct
// signal (kernel OOM record / OOM counters / runtime OOM message).
package analyze

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/SangWook16074/ci-crashlytics/internal/model"
)

// Failure types.
const (
	SystemOOM      = "SYSTEM_OOM"
	ContainerOOM   = "CONTAINER_OOM"
	AppHeapOOM     = "APPLICATION_HEAP_OOM"
	SuspectedOOM   = "SUSPECTED_OOM"
	KilledNotOOM   = "KILLED_NO_OOM_EVIDENCE"
	RunnerLost     = "RUNNER_CONNECTION_LOST"
	Timeout        = "TIMEOUT"
	Cancelled      = "CANCELLED"
	UnknownFailure = "UNKNOWN"
	NoFailure      = "NO_FAILURE_DETECTED"
)

// Confidence levels.
const (
	Confirmed = "CONFIRMED"
	Probable  = "PROBABLE"
	Suspected = "SUSPECTED"
	Unknown   = "UNKNOWN"
)

type KilledProc struct {
	PID       string `json:"pid"`
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	AnonRSSKB string `json:"anon_rss_kb,omitempty"`
	Invoker   string `json:"invoker,omitempty"`
	Source    string `json:"source"` // kernel-log
}

type Report struct {
	Failure         string   `json:"failure_type"`
	Confidence      string   `json:"confidence"`
	Summary         string   `json:"summary"`
	Evidence        []string `json:"evidence"`
	Limitations     []string `json:"limitations"`
	Recommendations []string `json:"recommendations"`
	Secondary       []string `json:"secondary_findings,omitempty"`

	Workflow   string `json:"workflow,omitempty"`
	Job        string `json:"job,omitempty"`
	FailedStep string `json:"failed_step,omitempty"`
	JobURL     string `json:"job_url,omitempty"`
	Conclusion string `json:"job_conclusion,omitempty"`

	Samples         int          `json:"samples"`
	FirstSample     time.Time    `json:"first_sample,omitempty"`
	LastSample      time.Time    `json:"last_sample,omitempty"`
	CollectorFinal  bool         `json:"collector_stopped_gracefully"`
	GapToJobEnd     string       `json:"gap_last_sample_to_job_end,omitempty"`
	MemTotalKB      uint64       `json:"mem_total_kb"`
	MemoryScope     string       `json:"memory_scope"` // "cgroup" when a cgroup limit binds, else "host"
	LimitKB         uint64       `json:"memory_limit_kb"`
	LastUsedKB      uint64       `json:"last_used_kb"`
	HostPeakPct     float64      `json:"host_peak_used_pct"`
	LastUsedPct     float64      `json:"last_used_pct"`
	LastAvailKB     uint64       `json:"last_available_kb"`
	PeakUsedPct     float64      `json:"peak_used_pct"`
	PeakAt          time.Time    `json:"peak_at,omitempty"`
	CgroupLimit     uint64       `json:"cgroup_limit_bytes,omitempty"`
	CgroupPeakPct   float64      `json:"cgroup_peak_pct,omitempty"`
	LastPSISome10   *float64     `json:"last_psi_some_avg10,omitempty"`
	LastPSIFull10   *float64     `json:"last_psi_full_avg10,omitempty"`
	TrendMBPerMin   float64      `json:"used_trend_mb_per_min"`
	TopAtPeak       []model.Proc `json:"top_processes_at_peak"`
	TopAtLast       []model.Proc `json:"top_processes_at_last_sample"`
	Killed          []KilledProc `json:"kernel_killed_processes,omitempty"`
	CollectorMaxRSS uint64       `json:"collector_max_rss_kb"`
	CollectorCPUPct float64      `json:"collector_avg_cpu_pct_of_one_core"`
}

// Thresholds. Deliberately conservative; documented in docs/diagnosis.md.
const (
	criticalUsedPct = 95.0
	warnUsedPct     = 85.0
	criticalPSIFull = 10.0
)

func Analyze(in *Input) Report {
	r := Report{Samples: len(in.Samples)}
	if in.Session != nil {
		r.Workflow, r.Job, r.MemTotalKB = in.Session.GitHub.Workflow, in.Session.GitHub.Job, in.Session.MemTotalKB
	}
	if j := in.Job; j != nil {
		r.Job, r.FailedStep, r.JobURL, r.Conclusion = j.Name, j.FailedStep, j.HTMLURL, j.Conclusion
		if j.Workflow != "" {
			r.Workflow = j.Workflow
		}
	}
	r.CollectorFinal = hasEvent(in.Events, model.EventStop) || (in.Checkpoint != nil && in.Checkpoint.Final)
	stats(in, &r)

	ev := &r.Evidence
	lim := &r.Limitations
	caps := model.Capabilities{}
	if in.Session != nil {
		caps = in.Session.Capabilities
	}
	if !caps.PSI {
		*lim = append(*lim, "Memory pressure (PSI) was not available on this kernel.")
	}
	if caps.KernelLog == "none" {
		*lim = append(*lim, "Kernel log was not readable; OOM victim names may be unknown.")
	}
	if !caps.VMStatOOMKill {
		*lim = append(*lim, "/proc/vmstat oom_kill counter was not available.")
	}
	if len(in.Samples) == 0 {
		*lim = append(*lim, "No samples were recovered.")
	}
	*lim = append(*lim, "Values are the last OBSERVED sample, not the exact moment of failure.")

	// --- direct signals --------------------------------------------------
	kernel := kernelKills(in.Events)
	r.Killed = kernel
	vmDelta, vmOK := counterDelta(in.Samples, func(s model.Sample) (uint64, bool) {
		if s.OOMKill == nil {
			return 0, false
		}
		return *s.OOMKill, true
	})
	cgKill, cgOK := counterDelta(in.Samples, func(s model.Sample) (uint64, bool) {
		if s.Cgroup == nil {
			return 0, false
		}
		return s.Cgroup.Events.OOMKill, true
	})
	cgOOM, _ := counterDelta(in.Samples, func(s model.Sample) (uint64, bool) {
		if s.Cgroup == nil {
			return 0, false
		}
		return s.Cgroup.Events.OOM, true
	})
	heap := heapMatches(in)
	exit := lastExit(in.Events)
	ann := ""
	if in.Job != nil {
		ann = strings.ToLower(strings.Join(in.Job.Annotations, "\n") + "\n" + strings.Join(in.Job.LogMatches, "\n"))
	}
	runnerLost := strings.Contains(ann, "lost communication") || strings.Contains(ann, "received a shutdown signal") ||
		strings.Contains(ann, "operating system is shutting down")
	jobFailed := in.Job != nil && in.Job.Conclusion != "" && in.Job.Conclusion != "success" && in.Job.Conclusion != "skipped"
	abrupt := !r.CollectorFinal && len(in.Samples) > 0 && in.Job != nil

	set := func(f, c, summary string) {
		if r.Failure == "" {
			r.Failure, r.Confidence, r.Summary = f, c, summary
		} else {
			r.Secondary = append(r.Secondary, fmt.Sprintf("%s (%s): %s", f, c, summary))
		}
	}
	containerLimited := r.CgroupLimit > 0

	// 1. Kernel log OOM record.
	for _, k := range kernel {
		if k.Scope == "memcg" && containerLimited {
			set(ContainerOOM, Confirmed, fmt.Sprintf("Kernel killed %s (pid %s) because the cgroup memory limit was reached.", k.Name, k.PID))
		} else {
			set(SystemOOM, Confirmed, fmt.Sprintf("Kernel OOM killer killed %s (pid %s).", k.Name, k.PID))
		}
		*ev = append(*ev, fmt.Sprintf("Kernel log: OOM kill of %s (pid %s, scope %s, anon-rss %s kB, triggered by %s).",
			k.Name, k.PID, k.Scope, orDash(k.AnonRSSKB), orDash(k.Invoker)))
		break
	}
	// 2. OOM counters.
	if len(kernel) == 0 {
		switch {
		case cgOK && cgKill > 0 && containerLimited && cgOOM > 0:
			set(ContainerOOM, Confirmed, fmt.Sprintf("cgroup memory.events recorded %d OOM kill(s) at its %s limit.", cgKill, humanBytes(r.CgroupLimit)))
		case vmOK && vmDelta > 0:
			set(SystemOOM, Confirmed, fmt.Sprintf("Kernel oom_kill counter increased by %d during the job.", vmDelta))
		case cgOK && cgKill > 0:
			set(SystemOOM, Probable, fmt.Sprintf("cgroup memory.events recorded %d OOM kill(s) (no cgroup limit; host OOM likely).", cgKill))
		}
	}
	if vmOK {
		*ev = append(*ev, fmt.Sprintf("/proc/vmstat oom_kill delta during observation: %d.", vmDelta))
	}
	if cgOK {
		*ev = append(*ev, fmt.Sprintf("cgroup memory.events delta: oom=%d oom_kill=%d.", cgOOM, cgKill))
	}
	// 3. Runtime OOM messages.
	if len(heap) > 0 {
		set(AppHeapOOM, Confirmed, "A runtime reported an out-of-memory error: "+heap[0])
		for i, h := range heap {
			if i >= 3 {
				break
			}
			*ev = append(*ev, "Output: "+h)
		}
	}
	// 4. Timeout / cancellation (only meaningful with job metadata).
	if strings.Contains(ann, "exceeded the maximum execution time") {
		set(Timeout, Confirmed, "The job exceeded its timeout-minutes.")
	} else if in.Job != nil && in.Job.Conclusion == "cancelled" && !runnerLost {
		set(Cancelled, Probable, "The run was cancelled (manually, by concurrency, or by a dependent failure).")
	}
	// 5. Runner lost / data stopped abruptly.
	if runnerLost {
		*ev = append(*ev, "GitHub reported that the runner stopped responding or was shut down (\"received a shutdown signal\" / \"lost communication\").")
	}
	if abrupt {
		*ev = append(*ev, "The collector did not stop gracefully (no final checkpoint): the VM/runner probably died.")
	}
	last := lastSample(in.Samples)
	if (runnerLost || abrupt) && last != nil {
		critical := r.LastUsedPct >= criticalUsedPct || (last.PSI != nil && last.PSI.FullAvg10 >= criticalPSIFull) ||
			(last.Cgroup != nil && last.Cgroup.MaxBytes > 0 && last.Cgroup.UsedPct() >= criticalUsedPct)
		rising := r.TrendMBPerMin > 0 && r.LastUsedPct >= warnUsedPct
		switch {
		case critical:
			set(SystemOOM, Probable, fmt.Sprintf("Runner died while memory was critical (%.1f%% used at last sample).", r.LastUsedPct))
			*lim = append(*lim, "No kernel OOM record was recovered; OOM is inferred from the last sample.")
		case rising:
			set(SuspectedOOM, Suspected, fmt.Sprintf("Runner died while memory was high and rising (%.1f%%, +%.0f MB/min).", r.LastUsedPct, r.TrendMBPerMin))
			*lim = append(*lim, "Memory was not yet critical at the last sample; the final spike (if any) was not observed.")
		case runnerLost:
			set(RunnerLost, Suspected, fmt.Sprintf("Runner was lost, but memory was not high at the last sample (%.1f%% used).", r.LastUsedPct))
		default:
			set(UnknownFailure, Unknown, "Data stopped abruptly without memory evidence.")
		}
	}
	// 6. SIGKILL without OOM evidence.
	if exit != nil {
		code, sig := exit.Fields["exit_code"], exit.Fields["signal"]
		*ev = append(*ev, fmt.Sprintf("Wrapped command %q exited with code %s%s.", exit.Name, code, map[bool]string{true: " (" + sig + ")", false: ""}[sig != ""]))
		killed := sig == "killed" || code == "137"
		if killed && r.Failure == "" {
			if vmOK && vmDelta == 0 && (!cgOK || cgKill == 0) {
				set(KilledNotOOM, Probable, "The command was SIGKILLed, but the kernel recorded no OOM kill. Something else killed it (timeout wrapper, test harness, manual kill).")
			} else if r.PeakUsedPct >= warnUsedPct {
				set(SuspectedOOM, Suspected, "The command was SIGKILLed while memory was high; OOM counters were unavailable.")
			} else {
				set(UnknownFailure, Unknown, "The command was SIGKILLed; no memory evidence.")
			}
		} else if code != "0" && r.Failure == "" {
			set(UnknownFailure, Unknown, "The command failed with a normal exit code and no memory-related evidence. This is most likely an ordinary build/test failure.")
		}
	}
	// 7. Fallbacks.
	if r.Failure == "" {
		switch {
		case jobFailed:
			set(UnknownFailure, Unknown, "The job failed, but no memory-related evidence was found.")
		case in.Job != nil && in.Job.Conclusion == "success":
			set(NoFailure, Confirmed, "The job succeeded.")
		default:
			set(NoFailure, Unknown, "No memory-related failure signal was observed by the collector. (The post step cannot see step results; the crashlytics-analyze workflow adds job status and logs.)")
		}
	}
	if r.PeakUsedPct >= warnUsedPct && r.Failure == NoFailure {
		r.Secondary = append(r.Secondary, fmt.Sprintf("Memory peaked at %.1f%%; the job is close to the runner's limit.", r.PeakUsedPct))
	}
	if r.PeakUsedPct > 0 {
		*ev = append(*ev, fmt.Sprintf("Peak observed memory: %.1f%% at %s; last observed: %.1f%%.", r.PeakUsedPct, r.PeakAt.Format("15:04:05Z"), r.LastUsedPct))
	}
	if r.TrendMBPerMin != 0 {
		*ev = append(*ev, fmt.Sprintf("Used-memory trend over the last observed minute: %+.0f MB/min.", r.TrendMBPerMin))
	}
	if r.LastPSIFull10 != nil {
		*ev = append(*ev, fmt.Sprintf("Last memory PSI: some avg10=%.1f full avg10=%.1f.", *r.LastPSISome10, *r.LastPSIFull10))
	}
	for _, e := range in.Events {
		if e.Type == model.EventPIDVanished && e.Fields["oom_moved"] == "true" && e.Fields["kind"] != "wrapper" && e.Fields["kind"] != "self" {
			*ev = append(*ev, fmt.Sprintf("Top consumer %s (pid %d, %s) disappeared in the same interval the OOM counter moved.", e.Name, e.PID, humanKB(atoiKB(e.Fields["last_rss_kb"]))))
		}
		if e.Type == model.EventCollectorErr {
			*lim = append(*lim, "Collector issue (does not affect the build): "+e.Message)
		}
	}
	if in.Job != nil {
		for _, m := range in.Job.LogMatches {
			if len(heap) == 0 {
				*ev = append(*ev, "Job log: "+m)
			}
		}
	}
	if (r.Failure == SystemOOM || r.Failure == ContainerOOM) && r.Confidence == Confirmed && r.PeakUsedPct < warnUsedPct {
		*lim = append(*lim, fmt.Sprintf("Memory grew faster than the sampling interval: the highest observed usage was only %.1f%%, so the process that caused the spike may not appear in the top list.", r.PeakUsedPct))
	}
	if !r.CollectorFinal && in.Job == nil && len(in.Samples) > 0 {
		*lim = append(*lim, "The collector did not stop gracefully; data after its last sample is missing.")
	}
	r.Recommendations = recommend(&r)
	r.Limitations = dedupe(r.Limitations)
	r.Evidence = dedupe(r.Evidence)
	return r
}

// effective returns used/limit (KB) for the memory scope that actually binds:
// the cgroup when it has a limit below host RAM, otherwise the host.
func effective(s model.Sample) (usedKB, limitKB uint64, scope string) {
	if s.Cgroup != nil && s.Cgroup.MaxBytes > 0 && (s.Mem.TotalKB == 0 || s.Cgroup.MaxBytes/1024 < s.Mem.TotalKB) {
		return s.Cgroup.CurrentBytes / 1024, s.Cgroup.MaxBytes / 1024, "cgroup"
	}
	return s.Mem.TotalKB - min(s.Mem.AvailableKB, s.Mem.TotalKB), s.Mem.TotalKB, "host"
}

func pct(used, limit uint64) float64 {
	if limit == 0 {
		return 0
	}
	return float64(used) * 100 / float64(limit)
}

func stats(in *Input, r *Report) {
	if len(in.Samples) == 0 {
		return
	}
	first, last := in.Samples[0], in.Samples[len(in.Samples)-1]
	r.FirstSample, r.LastSample = first.T, last.T
	peakIdx, peakPct := 0, -1.0
	var maxRSS uint64
	for i, s := range in.Samples {
		u, l, _ := effective(s)
		if p := pct(u, l); p > peakPct {
			peakIdx, peakPct = i, p
		}
		r.HostPeakPct = max(r.HostPeakPct, round1(s.Mem.UsedPct()))
		if s.Cgroup != nil && s.Cgroup.MaxBytes > 0 {
			r.CgroupLimit = s.Cgroup.MaxBytes
			r.CgroupPeakPct = max(r.CgroupPeakPct, round1(s.Cgroup.UsedPct()))
		}
		maxRSS = max(maxRSS, s.CollectorRSSKB)
	}
	r.CollectorMaxRSS = maxRSS
	if d := last.T.Sub(first.T).Seconds(); d > 0 && last.CollectorCPUms >= first.CollectorCPUms {
		r.CollectorCPUPct = float64(last.CollectorCPUms-first.CollectorCPUms) / 10 / d // ms / (s*1000) * 100
	}
	peak := in.Samples[peakIdx]
	r.PeakUsedPct, r.PeakAt = round1(peakPct), peak.T
	var lu, ll uint64
	lu, ll, r.MemoryScope = effective(last)
	r.LastUsedPct, r.LastUsedKB, r.LimitKB = round1(pct(lu, ll)), lu, ll
	r.LastAvailKB = last.Mem.AvailableKB
	if r.MemTotalKB == 0 {
		r.MemTotalKB = last.Mem.TotalKB
	}
	if last.PSI != nil {
		s, f := last.PSI.SomeAvg10, last.PSI.FullAvg10
		r.LastPSISome10, r.LastPSIFull10 = &s, &f
	}
	r.TopAtPeak = nonSelf(peak.Procs, 5)
	r.TopAtLast = nonSelf(last.Procs, 5)
	// trend over the last ~60s of samples, in the effective scope
	var ref *model.Sample
	for i := len(in.Samples) - 1; i >= 0; i-- {
		if last.T.Sub(in.Samples[i].T) >= 60*time.Second || i == 0 {
			ref = &in.Samples[i]
			break
		}
	}
	if ref != nil {
		if d := last.T.Sub(ref.T).Minutes(); d >= 0.5 { // shorter windows extrapolate noise
			ru, _, _ := effective(*ref)
			r.TrendMBPerMin = round1((float64(lu) - float64(ru)) / 1024 / d)
		}
	}
	if in.Job != nil && !in.Job.CompletedAt.IsZero() {
		r.GapToJobEnd = in.Job.CompletedAt.Sub(last.T).Round(time.Second).String()
	}
}

func nonSelf(ps []model.Proc, n int) []model.Proc {
	var out []model.Proc
	for _, p := range ps {
		if p.Kind == "self" || p.Kind == "wrapper" {
			continue
		}
		out = append(out, p)
		if len(out) == n {
			break
		}
	}
	return out
}

func kernelKills(evs []model.Event) []KilledProc {
	var out []KilledProc
	for _, e := range evs {
		if e.Type == model.EventKernelOOM {
			out = append(out, KilledProc{PID: e.Fields["pid"], Name: e.Name, Scope: e.Fields["scope"], AnonRSSKB: e.Fields["anon_rss_kb"],
				Invoker: e.Fields["invoker"], Source: "kernel-log"})
		}
	}
	return out
}

// counterDelta is last-first over samples where the counter is available.
func counterDelta(ss []model.Sample, get func(model.Sample) (uint64, bool)) (uint64, bool) {
	var first, last uint64
	ok := false
	for _, s := range ss {
		v, has := get(s)
		if !has {
			continue
		}
		if !ok {
			first, ok = v, true
		}
		last = v
	}
	if !ok || last < first {
		return 0, ok
	}
	return last - first, true
}

var heapPatterns = map[string]bool{"jvm-heap": true, "jvm-generic": true, "node-heap": true, "go-oom": true, "python-memerror": true,
	"dart-oom": true, "rust-alloc": true, "cc-oom": true, "kotlin-daemon-oom": true}

func heapMatches(in *Input) []string {
	var out []string
	for _, e := range in.Events {
		if e.Type == model.EventOutputMatch && heapPatterns[e.Fields["pattern"]] {
			out = append(out, e.Message)
		}
	}
	if in.Job != nil {
		out = append(out, matchHeapLines(in.Job.LogMatches)...)
	}
	return out
}

func lastExit(evs []model.Event) *model.Event {
	var out *model.Event
	for i := range evs {
		if evs[i].Type == model.EventProcessExit {
			out = &evs[i]
		}
	}
	// prefer the last failing command over the last command
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == model.EventProcessExit && evs[i].Fields["exit_code"] != "0" {
			return &evs[i]
		}
	}
	return out
}

func lastSample(ss []model.Sample) *model.Sample {
	if len(ss) == 0 {
		return nil
	}
	return &ss[len(ss)-1]
}

func hasEvent(evs []model.Event, t string) bool {
	for _, e := range evs {
		if e.Type == t {
			return true
		}
	}
	return false
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	out := xs[:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func round1(f float64) float64 { return float64(int64(f*10+0.5*sign(f))) / 10 }
func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

func atoiKB(s string) uint64 { n, _ := strconv.ParseUint(s, 10, 64); return n }

func humanKB(kb uint64) string {
	switch {
	case kb >= 1<<20:
		return fmt.Sprintf("%.1f GiB", float64(kb)/(1<<20))
	case kb >= 1<<10:
		return fmt.Sprintf("%.0f MiB", float64(kb)/(1<<10))
	}
	return fmt.Sprintf("%d KiB", kb)
}

func humanBytes(b uint64) string { return humanKB(b / 1024) }

func recommend(r *Report) []string {
	kinds := map[string]model.Proc{}
	procs := append(append([]model.Proc{}, r.TopAtPeak...), r.TopAtLast...)
	for _, p := range procs {
		if _, ok := kinds[p.Kind]; !ok {
			kinds[p.Kind] = p
		}
	}
	memFailure := map[string]bool{SystemOOM: true, ContainerOOM: true, AppHeapOOM: true, SuspectedOOM: true}[r.Failure]
	if !memFailure && r.PeakUsedPct < warnUsedPct {
		if r.Failure == KilledNotOOM {
			return []string{"Check timeouts or test harnesses that send SIGKILL; memory was not the cause according to kernel counters."}
		}
		return nil
	}
	var out []string
	if r.Failure == AppHeapOOM {
		out = append(out, "The process hit its own heap limit, not the machine's. Raise the runtime heap limit (-Xmx / --max-old-space-size) only if the runner has free memory; otherwise reduce memory use.")
	}
	if p, ok := kinds["gradle-daemon"]; ok {
		out = append(out, fmt.Sprintf("Gradle daemon used %s%s: review org.gradle.jvmargs (-Xmx) and org.gradle.workers.max in gradle.properties.", humanKB(p.RSSKB), heapNote(p)))
	}
	if p, ok := kinds["kotlin-daemon"]; ok {
		out = append(out, fmt.Sprintf("Kotlin compile daemon used %s: set kotlin.daemon.jvmargs, or kotlin.compiler.execution.strategy=in-process to avoid a second JVM.", humanKB(p.RSSKB)))
	}
	if _, ok := kinds["gradle-worker"]; ok {
		out = append(out, "Multiple Gradle worker JVMs were running: lower org.gradle.workers.max or test maxParallelForks.")
	}
	if p, ok := kinds["node"]; ok {
		out = append(out, fmt.Sprintf("Node.js used %s%s: check --max-old-space-size and parallel workers (jest --maxWorkers, webpack/thread-loader).", humanKB(p.RSSKB), heapNote(p)))
	}
	if _, ok := kinds["jest-worker"]; ok {
		out = append(out, "Jest workers are running in parallel: try --maxWorkers=2 or --workerIdleMemoryLimit.")
	}
	if _, ok := kinds["dart"]; ok {
		out = append(out, "Dart/Flutter compilers are memory heavy: avoid building several targets in parallel in one job.")
	}
	if _, ok := kinds["dart-frontend"]; ok {
		out = append(out, "Dart frontend_server is running: avoid running several Flutter builds in parallel in one job.")
	}
	for _, k := range []string{"rustc", "cc", "linker", "go"} {
		if _, ok := kinds[k]; ok {
			out = append(out, "Compiler/linker processes are memory heavy: limit build parallelism (cargo -j, make -j, GOMAXPROCS/-p).")
			break
		}
	}
	if r.Failure == ContainerOOM {
		out = append(out, fmt.Sprintf("The container limit (%s) was reached: raise the container memory limit or reduce memory use inside it.", humanBytes(r.CgroupLimit)))
	} else {
		out = append(out, fmt.Sprintf("If memory use is expected, use a larger runner (this one had %s).", humanKB(r.MemTotalKB)))
	}
	return out
}

func heapNote(p model.Proc) string {
	if p.HeapMax != "" {
		return " with " + p.HeapMax
	}
	return ""
}

// SortProcs is exported for renderers.
func SortProcs(ps []model.Proc) {
	sort.Slice(ps, func(i, j int) bool { return ps[i].RSSKB > ps[j].RSSKB })
}
