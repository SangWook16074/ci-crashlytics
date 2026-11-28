package collector

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Privacy: we never store raw argv. We keep only
//   - the executable basename,
//   - a small allow-list of well-known, non-sensitive markers that identify
//     what a process is (e.g. GradleDaemon, KotlinCompileDaemon),
//   - heap limit flags (-Xmx, --max-old-space-size) which are needed to give
//     memory advice.
// Everything else (paths, URLs, tokens, arbitrary args) is dropped.

var markers = []struct{ needle, kind string }{
	{"org.gradle.launcher.daemon.bootstrap.GradleDaemon", "gradle-daemon"},
	{"GradleWorkerMain", "gradle-worker"},
	{"org.gradle.wrapper.GradleWrapperMain", "gradle-wrapper"},
	{"KotlinCompileDaemon", "kotlin-daemon"},
	{"org.jetbrains.kotlin.daemon", "kotlin-daemon"},
	{"com.android.tools.r8", "r8"},
	{"aapt2", "aapt2"},
	{"jest-worker", "jest-worker"},
	{"frontend_server", "dart-frontend"},
	{"Runner.Worker", "runner"},
	{"Runner.Listener", "runner"},
	{"tsserver", "tsserver"},
	{"webpack", "webpack"},
	{"next build", "next"},
	{"vite", "vite"},
}

var kindByComm = map[string]string{
	"java": "jvm", "node": "node", "dart": "dart", "dartaotruntime": "dart",
	"rustc": "rustc", "cargo": "cargo", "cc1": "cc", "cc1plus": "cc", "ld": "linker", "ld.lld": "linker",
	"lld": "linker", "mold": "linker", "go": "go", "compile": "go", "python": "python", "python3": "python",
	"dockerd": "docker", "containerd": "docker", "clang": "cc", "clang++": "cc", "gcc": "cc", "g++": "cc",
	"swift-frontend": "swift", "kotlinc": "kotlin", "bazel": "bazel", "esbuild": "esbuild", "tsc": "tsc",
	"Runner.Worker": "runner", "Runner.Listener": "runner", "ci-crashlytics": "self",
}

var reHeap = regexp.MustCompile(`^(-Xmx\S+|--max-old-space-size=\d+|--max_old_space_size=\d+)$`)

// Summarize returns (redacted command summary, kind, heap limit).
func Summarize(comm string, argv []string) (string, string, string) {
	kind := kindByComm[comm]
	joined := strings.Join(argv, " ")
	var parts []string
	if len(argv) > 0 {
		parts = append(parts, filepath.Base(argv[0]))
	}
	for _, m := range markers {
		if strings.Contains(joined, m.needle) {
			parts = append(parts, m.needle)
			kind = m.kind
			break
		}
	}
	heap := ""
	for _, a := range argv {
		if reHeap.MatchString(a) {
			heap = a
		}
	}
	if heap != "" {
		parts = append(parts, heap)
	}
	if kind == "" && strings.HasPrefix(comm, "Runner.") {
		kind = "runner"
	}
	s := strings.Join(parts, " ")
	if len(s) > 160 {
		s = s[:160]
	}
	return s, kind, heap
}
