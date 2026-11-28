package wrap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRecordsHeapOOMAndExitCode(t *testing.T) {
	dir := t.TempDir()
	code := Run(dir, []string{"sh", "-c", `echo 'Exception in thread "main" java.lang.OutOfMemoryError: Java heap space' 1>&2; exit 3`})
	if code != 3 {
		t.Fatal(code)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "wrapper-events.ndjson"))
	s := string(b)
	if !strings.Contains(s, `"pattern":"jvm-heap"`) || !strings.Contains(s, `"exit_code":"3"`) {
		t.Fatal(s)
	}
}

func TestRunSIGKILL(t *testing.T) {
	dir := t.TempDir()
	code := Run(dir, []string{"sh", "-c", "kill -9 $$"})
	if code != 137 {
		t.Fatal(code)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "wrapper-events.ndjson"))
	if !strings.Contains(string(b), `"signal":"killed"`) {
		t.Fatal(string(b))
	}
}

func TestRunFailOpenWhenDirUnwritable(t *testing.T) {
	if code := Run("/dev/null/nope", []string{"true"}); code != 0 {
		t.Fatal(code)
	}
}

func TestPatterns(t *testing.T) {
	for _, l := range []string{"FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory",
		"fatal error: runtime: out of memory", "memory allocation of 1048576 bytes failed",
		"Gradle build daemon disappeared unexpectedly (it may have been killed or may have crashed)"} {
		if _, ok := MatchLine(l); !ok {
			t.Errorf("no match: %s", l)
		}
	}
	if _, ok := MatchLine("BUILD SUCCESSFUL in 3m"); ok {
		t.Error("false positive")
	}
}
