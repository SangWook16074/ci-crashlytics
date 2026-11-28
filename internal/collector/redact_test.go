package collector

import (
	"strings"
	"testing"
)

func TestSummarizeRedacts(t *testing.T) {
	argv := []string{"/usr/lib/jvm/bin/java", "-Xmx4g", "-Dtoken=ghp_SECRET", "-cp", "/home/runner/work/private-repo/x.jar",
		"org.gradle.launcher.daemon.bootstrap.GradleDaemon", "--password", "hunter2"}
	cmd, kind, heap := Summarize("java", argv)
	if kind != "gradle-daemon" || heap != "-Xmx4g" {
		t.Fatal(kind, heap)
	}
	for _, bad := range []string{"SECRET", "hunter2", "private-repo", "/home/runner"} {
		if strings.Contains(cmd, bad) {
			t.Fatalf("leaked %q in %q", bad, cmd)
		}
	}
	if cmd != "java org.gradle.launcher.daemon.bootstrap.GradleDaemon -Xmx4g" {
		t.Fatal(cmd)
	}
	_, k, h := Summarize("node", []string{"node", "--max-old-space-size=4096", "build.js", "API_KEY=xyz"})
	if k != "node" || h != "--max-old-space-size=4096" {
		t.Fatal(k, h)
	}
}
