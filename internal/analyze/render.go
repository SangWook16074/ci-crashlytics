package analyze

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/SangWook16074/ci-crashlytics/internal/model"
)

func RenderJSON(w io.Writer, r Report) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(r)
}

func procLabel(p model.Proc) string {
	s := p.Name
	if p.Kind != "" && p.Kind != p.Name {
		s += " [" + p.Kind + "]"
	}
	if p.HeapMax != "" {
		s += " " + p.HeapMax
	}
	return s
}

func RenderText(w io.Writer, r Report) {
	line := strings.Repeat("=", 50)
	fmt.Fprintf(w, "CI Crashlytics\n%s\n\n", line)
	if r.Workflow != "" {
		fmt.Fprintf(w, "Workflow: %s\n", r.Workflow)
	}
	if r.Job != "" {
		fmt.Fprintf(w, "Job: %s\n", r.Job)
	}
	if r.FailedStep != "" {
		fmt.Fprintf(w, "Step: %s\n", r.FailedStep)
	}
	fmt.Fprintf(w, "\nFailure Type: %s\nConfidence: %s\n%s\n\n", r.Failure, r.Confidence, r.Summary)
	if r.Samples > 0 {
		fmt.Fprintf(w, "Last Observed Memory: %s / %s (%.1f%%, %s)\n", humanKB(r.LastUsedKB), humanKB(r.LimitKB), r.LastUsedPct, r.MemoryScope)
		fmt.Fprintf(w, "Peak Observed Memory: %.1f%% at %s\n", r.PeakUsedPct, r.PeakAt.Format("15:04:05 UTC"))
		if r.MemoryScope == "cgroup" {
			fmt.Fprintf(w, "Host RAM: %s (peak %.1f%%)\n", humanKB(r.MemTotalKB), r.HostPeakPct)
		}
		fmt.Fprintf(w, "Last Successful Sample: %s (%d samples)\n", r.LastSample.Format("15:04:05 UTC"), r.Samples)
		if r.GapToJobEnd != "" {
			fmt.Fprintf(w, "Gap to job end reported by GitHub: %s\n", r.GapToJobEnd)
		}
	}
	if len(r.Killed) > 0 {
		fmt.Fprintf(w, "\nKilled by Kernel OOM Killer:\n")
		for _, k := range r.Killed {
			fmt.Fprintf(w, "- %s (pid %s, anon-rss %s kB, scope %s)\n", k.Name, k.PID, orDash(k.AnonRSSKB), k.Scope)
		}
	}
	top := r.TopAtPeak
	if len(top) > 0 {
		fmt.Fprintf(w, "\nTop Memory Consumers (at peak, RSS):\n\n")
		for i, p := range top {
			fmt.Fprintf(w, "%d. %-40s %10s  (pid %d)\n", i+1, procLabel(p), humanKB(p.RSSKB), p.PID)
		}
	}
	list := func(title string, xs []string) {
		if len(xs) == 0 {
			return
		}
		fmt.Fprintf(w, "\n%s:\n", title)
		for _, x := range xs {
			fmt.Fprintf(w, "- %s\n", x)
		}
	}
	list("Evidence", r.Evidence)
	list("Other Findings", r.Secondary)
	list("Recommended Actions", r.Recommendations)
	list("Limitations", r.Limitations)
	if r.CollectorMaxRSS > 0 {
		fmt.Fprintf(w, "\nCollector overhead: max RSS %s, avg CPU %.2f%% of one core\n", humanKB(r.CollectorMaxRSS), r.CollectorCPUPct)
	}
	fmt.Fprintf(w, "\n%s\n", line)
}

func RenderMarkdown(w io.Writer, r Report) {
	icon := map[string]string{Confirmed: "🔴", Probable: "🟠", Suspected: "🟡", Unknown: "⚪"}[r.Confidence]
	if r.Failure == NoFailure {
		icon = "🟢"
	}
	title := r.Job
	if title == "" {
		title = "job"
	}
	fmt.Fprintf(w, "## CI Crashlytics: %s\n\n", title)
	fmt.Fprintf(w, "%s **%s**, confidence **%s**\n\n%s\n\n", icon, r.Failure, r.Confidence, r.Summary)
	if r.JobURL != "" {
		fmt.Fprintf(w, "[Job](%s)", r.JobURL)
		if r.FailedStep != "" {
			fmt.Fprintf(w, " · failed step: `%s`", r.FailedStep)
		}
		fmt.Fprint(w, "\n\n")
	}
	if r.Samples > 0 {
		fmt.Fprintf(w, "| Metric | Value |\n|---|---|\n")
		fmt.Fprintf(w, "| Last observed memory | %s / %s (%.1f%%, %s) |\n", humanKB(r.LastUsedKB), humanKB(r.LimitKB), r.LastUsedPct, r.MemoryScope)
		fmt.Fprintf(w, "| Peak observed memory | %.1f%% at %s |\n", r.PeakUsedPct, r.PeakAt.Format("15:04:05 UTC"))
		if r.MemoryScope == "cgroup" {
			fmt.Fprintf(w, "| Host RAM | %s (peak %.1f%%) |\n", humanKB(r.MemTotalKB), r.HostPeakPct)
		}
		fmt.Fprintf(w, "| Last sample | %s (%d samples) |\n", r.LastSample.Format("15:04:05 UTC"), r.Samples)
		fmt.Fprintf(w, "| Collector stopped gracefully | %v |\n", r.CollectorFinal)
		fmt.Fprintf(w, "| Collector overhead | %s RSS, %.2f%% CPU |\n\n", humanKB(r.CollectorMaxRSS), r.CollectorCPUPct)
	}
	if len(r.Killed) > 0 {
		fmt.Fprintf(w, "**Killed by kernel OOM killer:** ")
		var ks []string
		for _, k := range r.Killed {
			ks = append(ks, fmt.Sprintf("`%s` (pid %s)", k.Name, k.PID))
		}
		fmt.Fprintf(w, "%s\n\n", strings.Join(ks, ", "))
	}
	if len(r.TopAtPeak) > 0 {
		fmt.Fprintf(w, "**Top memory consumers at peak (RSS)**\n\n| # | Process | RSS | PID |\n|---|---|---|---|\n")
		for i, p := range r.TopAtPeak {
			fmt.Fprintf(w, "| %d | `%s` | %s | %d |\n", i+1, procLabel(p), humanKB(p.RSSKB), p.PID)
		}
		fmt.Fprintln(w)
	}
	list := func(title string, xs []string) {
		if len(xs) == 0 {
			return
		}
		fmt.Fprintf(w, "**%s**\n\n", title)
		for _, x := range xs {
			fmt.Fprintf(w, "- %s\n", x)
		}
		fmt.Fprintln(w)
	}
	list("Evidence", r.Evidence)
	list("Other findings", r.Secondary)
	list("Recommended actions", r.Recommendations)
	if len(r.Limitations) > 0 {
		fmt.Fprintf(w, "<details><summary>Limitations</summary>\n\n")
		for _, x := range r.Limitations {
			fmt.Fprintf(w, "- %s\n", x)
		}
		fmt.Fprintf(w, "\n</details>\n\n")
	}
}
