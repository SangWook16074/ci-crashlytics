package procfs

import (
	"regexp"
	"strings"
)

// KernelOOM is one OOM kill reported by the kernel log.
type KernelOOM struct {
	Raw        string // the "Killed process" line, timestamp stripped
	Scope      string // "memcg" | "global" | ""
	Constraint string // CONSTRAINT_NONE | CONSTRAINT_MEMCG | ...
	MemCG      string // oom_memcg=...
	PID        string
	Name       string
	AnonRSSKB  string
	Invoker    string // process that triggered the OOM (not necessarily the victim)
	Uptime     string // dmesg [seconds] prefix if present
}

var (
	reKilled   = regexp.MustCompile(`(Memory cgroup out of memory|Out of memory)[^:]*: Killed process (\d+) \(([^)]*)\)(?:.*?anon-rss:(\d+)kB)?`)
	reInvoked  = regexp.MustCompile(`(\S+) invoked oom-killer:`)
	reTSPrefix = regexp.MustCompile(`^\[\s*([0-9.]+)\]\s*`)
)

// ParseKernelOOM extracts OOM kills from dmesg-style text. It joins the
// "invoked oom-killer", "oom-kill:constraint=" and "Killed process" lines,
// which the kernel prints in that order for a single event.
func ParseKernelOOM(text string) []KernelOOM {
	var out []KernelOOM
	var invoker, constraint, memcg, cpid string
	for _, line := range strings.Split(text, "\n") {
		uptime := ""
		if m := reTSPrefix.FindStringSubmatch(line); m != nil {
			uptime = m[1]
			line = line[len(m[0]):]
		}
		if m := reInvoked.FindStringSubmatch(line); m != nil {
			invoker, constraint, memcg, cpid = m[1], "", "", ""
			continue
		}
		if i := strings.Index(line, "oom-kill:"); i >= 0 {
			kv := map[string]string{}
			for _, part := range strings.Split(line[i+len("oom-kill:"):], ",") {
				k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
				kv[k] = v
			}
			constraint, memcg, cpid = kv["constraint"], kv["oom_memcg"], kv["pid"]
			continue
		}
		if m := reKilled.FindStringSubmatch(line); m != nil {
			k := KernelOOM{Raw: strings.TrimSpace(line), PID: m[2], Name: m[3], AnonRSSKB: m[4], Invoker: invoker, Uptime: uptime}
			if strings.HasPrefix(m[1], "Memory cgroup") {
				k.Scope = "memcg"
			} else {
				k.Scope = "global"
			}
			if cpid == m[2] {
				k.Constraint, k.MemCG = constraint, memcg
			}
			if k.Constraint == "CONSTRAINT_MEMCG" {
				k.Scope = "memcg"
			}
			out = append(out, k)
			invoker, constraint, memcg, cpid = "", "", "", ""
		}
	}
	return out
}
