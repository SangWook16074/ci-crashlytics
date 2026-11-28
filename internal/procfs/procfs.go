// Package procfs reads the small subset of /proc and cgroup v2 files the
// collector needs. Every reader takes an FS root so tests can use fixtures.
package procfs

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/SangWook16074/ci-crashlytics/internal/model"
)

type FS struct {
	Proc   string // usually /proc
	Cgroup string // usually /sys/fs/cgroup
}

func Default() FS { return FS{Proc: "/proc", Cgroup: "/sys/fs/cgroup"} }

func (f FS) p(parts ...string) string { return filepath.Join(append([]string{f.Proc}, parts...)...) }

// kvKB parses "Key:   123 kB" style files.
func kvKB(data []byte) map[string]uint64 {
	out := make(map[string]uint64, 64)
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		k, v, ok := bytes.Cut(line, []byte{':'})
		if !ok {
			continue
		}
		fields := bytes.Fields(v)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseUint(string(fields[0]), 10, 64)
		if err != nil {
			continue
		}
		out[string(k)] = n
	}
	return out
}

func (f FS) MemInfo() (model.MemInfo, error) {
	b, err := os.ReadFile(f.p("meminfo"))
	if err != nil {
		return model.MemInfo{}, err
	}
	m := kvKB(b)
	mi := model.MemInfo{
		TotalKB: m["MemTotal"], AvailableKB: m["MemAvailable"], FreeKB: m["MemFree"],
		SwapTotalKB: m["SwapTotal"], SwapFreeKB: m["SwapFree"], ShmemKB: m["Shmem"],
	}
	if mi.TotalKB == 0 {
		return mi, errors.New("meminfo: MemTotal missing")
	}
	return mi, nil
}

// PSI parses /proc/pressure/memory.
func (f FS) PSI() (*model.PSI, error) {
	return parsePSIFile(f.p("pressure", "memory"))
}

func parsePSIFile(path string) (*model.PSI, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePSI(b)
}

func ParsePSI(b []byte) (*model.PSI, error) {
	p := &model.PSI{}
	seen := false
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		var avg10 float64
		var total uint64
		for _, kv := range fields[1:] {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "avg10":
				avg10, _ = strconv.ParseFloat(v, 64)
			case "total":
				total, _ = strconv.ParseUint(v, 10, 64)
			}
		}
		switch fields[0] {
		case "some":
			p.SomeAvg10, p.SomeTotal, seen = avg10, total, true
		case "full":
			p.FullAvg10, p.FullTotal, seen = avg10, total, true
		}
	}
	if !seen {
		return nil, errors.New("psi: unrecognized format")
	}
	return p, nil
}

// VMStatOOMKill returns the host-wide oom_kill counter (kernel >= 4.13).
// It is NOT namespaced: inside a container it still reflects the host.
func (f FS) VMStatOOMKill() (uint64, error) {
	b, err := os.ReadFile(f.p("vmstat"))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "oom_kill "); ok {
			return strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, errors.New("vmstat: oom_kill not present")
}

func (f FS) Load1() float64 {
	b, err := os.ReadFile(f.p("loadavg"))
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return v
}

// CgroupPath resolves the cgroup v2 path of a pid from /proc/<pid>/cgroup.
// Returns version 2 and the path, version 1 if only v1 hierarchies exist.
func (f FS) CgroupPath(pid string) (int, string, error) {
	b, err := os.ReadFile(f.p(pid, "cgroup"))
	if err != nil {
		return 0, "", err
	}
	return ParseProcCgroup(b)
}

func ParseProcCgroup(b []byte) (int, string, error) {
	v1 := false
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" && parts[1] == "" {
			return 2, parts[2], nil
		}
		v1 = true
	}
	if v1 {
		return 1, "", nil
	}
	return 0, "", errors.New("cgroup: unrecognized format")
}

// Cgroup reads cgroup v2 memory files for the given cgroup path. Inside a
// container with a private cgroup namespace the path is "/" and the files
// live directly under the mount root.
func (f FS) CgroupMem(path string) (*model.Cgroup, error) {
	dir := filepath.Join(f.Cgroup, path)
	cur, err := readUint(filepath.Join(dir, "memory.current"))
	if err != nil {
		return nil, err
	}
	c := &model.Cgroup{CurrentBytes: cur}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
		s := strings.TrimSpace(string(b))
		if s != "max" {
			c.MaxBytes, _ = strconv.ParseUint(s, 10, 64)
		}
	}
	c.SwapCurrent, _ = readUint(filepath.Join(dir, "memory.swap.current"))
	if b, err := os.ReadFile(filepath.Join(dir, "memory.events")); err == nil {
		ev := kvSpace(b)
		c.Events = model.CgroupEvents{Low: ev["low"], High: ev["high"], Max: ev["max"], OOM: ev["oom"], OOMKill: ev["oom_kill"]}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.stat")); err == nil {
		st := kvSpace(b)
		c.AnonBytes, c.FileBytes = st["anon"], st["file"]
	}
	return c, nil
}

// FindMemoryCgroup walks up from path until it finds a directory that has
// memory.current (the root cgroup on the host does not).
func (f FS) FindMemoryCgroup(path string) (string, bool) {
	for p := path; ; p = filepath.Dir(p) {
		if _, err := os.Stat(filepath.Join(f.Cgroup, p, "memory.current")); err == nil {
			return p, true
		}
		if p == "/" || p == "." || p == "" {
			return "", false
		}
	}
}

func kvSpace(b []byte) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
			out[k] = n
		}
	}
	return out
}

func readUint(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

// ProcStat is the subset of /proc/<pid>/stat + status we use.
type ProcStat struct {
	PID         int
	PPID        int
	Comm        string
	State       byte
	UTimeTicks  uint64
	STimeTicks  uint64
	RSSKB       uint64 // VmRSS from status (stat rss is pages and less readable)
	OOMScore    int
	OOMScoreAdj int
}

// ParseStat parses /proc/<pid>/stat. comm may contain spaces and parens, so
// we split on the LAST ')'.
func ParseStat(b []byte) (ProcStat, error) {
	s := string(b)
	open := strings.IndexByte(s, '(')
	close := strings.LastIndexByte(s, ')')
	if open < 0 || close < open {
		return ProcStat{}, errors.New("stat: malformed")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(s[:open]))
	if err != nil {
		return ProcStat{}, fmt.Errorf("stat: pid: %w", err)
	}
	rest := strings.Fields(s[close+1:])
	// rest[0]=state(3) rest[1]=ppid(4) ... rest[11]=utime(14) rest[12]=stime(15)
	if len(rest) < 13 {
		return ProcStat{}, errors.New("stat: too few fields")
	}
	ps := ProcStat{PID: pid, Comm: s[open+1 : close]}
	if len(rest[0]) > 0 {
		ps.State = rest[0][0]
	}
	ps.PPID, _ = strconv.Atoi(rest[1])
	ps.UTimeTicks, _ = strconv.ParseUint(rest[11], 10, 64)
	ps.STimeTicks, _ = strconv.ParseUint(rest[12], 10, 64)
	if len(rest) > 21 { // field 24: rss in pages
		pages, _ := strconv.ParseUint(rest[21], 10, 64)
		ps.RSSKB = pages * uint64(os.Getpagesize()) / 1024
	}
	return ps, nil
}

// ReadProc reads stat + VmRSS + oom scores for one pid. Processes can vanish
// at any time; callers must tolerate errors.
func (f FS) ReadProc(pid string) (ProcStat, error) {
	b, err := os.ReadFile(f.p(pid, "stat"))
	if err != nil {
		return ProcStat{}, err
	}
	ps, err := ParseStat(b)
	if err != nil {
		return ps, err
	}
	if sb, err := os.ReadFile(f.p(pid, "status")); err == nil {
		ps.RSSKB = kvKB(sb)["VmRSS"] // absent for kernel threads -> 0
	}
	if v, err := os.ReadFile(f.p(pid, "oom_score")); err == nil {
		ps.OOMScore, _ = strconv.Atoi(strings.TrimSpace(string(v)))
	}
	if v, err := os.ReadFile(f.p(pid, "oom_score_adj")); err == nil {
		ps.OOMScoreAdj, _ = strconv.Atoi(strings.TrimSpace(string(v)))
	}
	return ps, nil
}

// ReadProcLight reads only /proc/<pid>/stat (one file per process). Used for
// the full process scan; RSS comes from the stat rss field.
func (f FS) ReadProcLight(pid string) (ProcStat, error) {
	b, err := os.ReadFile(f.p(pid, "stat"))
	if err != nil {
		return ProcStat{}, err
	}
	return ParseStat(b)
}

// ReadOOM fills oom_score / oom_score_adj (only done for the top-N).
func (f FS) ReadOOM(ps *ProcStat) {
	pid := strconv.Itoa(ps.PID)
	if v, err := os.ReadFile(f.p(pid, "oom_score")); err == nil {
		ps.OOMScore, _ = strconv.Atoi(strings.TrimSpace(string(v)))
	}
	if v, err := os.ReadFile(f.p(pid, "oom_score_adj")); err == nil {
		ps.OOMScoreAdj, _ = strconv.Atoi(strings.TrimSpace(string(v)))
	}
}

// Cmdline returns argv split on NUL. Callers MUST redact before storing.
func (f FS) Cmdline(pid string) []string {
	b, err := os.ReadFile(f.p(pid, "cmdline"))
	if err != nil || len(b) == 0 {
		return nil
	}
	b = bytes.TrimRight(b, "\x00")
	return strings.Split(string(b), "\x00")
}

// PIDs lists numeric entries in /proc.
func (f FS) PIDs() ([]string, error) {
	d, err := os.Open(f.Proc)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	out := names[:0]
	for _, n := range names {
		if n != "" && n[0] >= '0' && n[0] <= '9' {
			out = append(out, n)
		}
	}
	return out, nil
}

// SelfStatus returns VmRSS (KB) and utime+stime (ticks) for the current process.
func (f FS) Self() (rssKB, cpuTicks uint64) {
	ps, err := f.ReadProc("self")
	if err != nil {
		return 0, 0
	}
	return ps.RSSKB, ps.UTimeTicks + ps.STimeTicks
}

// ScanLines is a tiny helper used by kernel log parsing.
func ScanLines(b []byte, fn func(string)) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		fn(sc.Text())
	}
}
