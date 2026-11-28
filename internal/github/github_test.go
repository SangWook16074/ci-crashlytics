package github

import (
	"strings"
	"testing"
)

func TestFilterLogSkipsOwnReportAndStripsCommands(t *testing.T) {
	log := `2026-11-28T04:53:10.1Z Exception in thread "main" java.lang.OutOfMemoryError: Java heap space
2026-11-28T04:53:11.1Z ##[error]Process completed with exit code 1.
2026-11-28T04:53:12.1Z CI Crashlytics
2026-11-28T04:53:12.1Z ==================================================
2026-11-28T04:53:12.2Z A runtime reported an out-of-memory error: Exception in thread "main" java.lang.OutOfMemoryError: Java heap space
2026-11-28T04:53:12.3Z - Output: Exception in thread "main" java.lang.OutOfMemoryError: Java heap space
2026-11-28T04:53:12.4Z Collector overhead: max RSS 13 MiB, avg CPU 1.32% of one core
2026-11-28T04:54:00.0Z ##[error]The runner has received a shutdown signal. This can happen when the runner service is stopped.
`
	got, err := FilterLog(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`Exception in thread "main" java.lang.OutOfMemoryError: Java heap space`,
		`The runner has received a shutdown signal. This can happen when the runner service is stopped.`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s", strings.Join(got, "\n"))
	}
}
