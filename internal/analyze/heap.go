package analyze

import "github.com/SangWook16074/ci-crashlytics/internal/wrap"

// matchHeapLines filters job-log lines down to runtime OOM messages.
func matchHeapLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if p, ok := wrap.MatchLine(l); ok && heapPatterns[p.ID] {
			out = append(out, l)
		}
	}
	return out
}
