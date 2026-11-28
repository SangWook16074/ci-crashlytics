// Package wrap implements `ci-crashlytics run -- <cmd>`: it runs a command
// unchanged (stdout/stderr pass through), records how it exited and whether
// its output contained well-known out-of-memory messages.
package wrap

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SangWook16074/ci-crashlytics/internal/model"
)

// Pattern is an output signature of an application-level OOM.
type Pattern struct {
	ID      string
	Runtime string
	Re      *regexp.Regexp
}

var Patterns = []Pattern{
	{"jvm-heap", "jvm", regexp.MustCompile(`java\.lang\.OutOfMemoryError: (Java heap space|GC overhead limit exceeded|Metaspace|Direct buffer memory|unable to create native thread|Requested array size exceeds VM limit)`)},
	{"jvm-generic", "jvm", regexp.MustCompile(`java\.lang\.OutOfMemoryError`)},
	{"node-heap", "node", regexp.MustCompile(`(JavaScript heap out of memory|Reached heap limit Allocation failed|FATAL ERROR: .*Allocation failed)`)},
	{"go-oom", "go", regexp.MustCompile(`fatal error: runtime: out of memory`)},
	{"python-memerror", "python", regexp.MustCompile(`^MemoryError\b|\bMemoryError$`)},
	{"dart-oom", "dart", regexp.MustCompile(`(Out of Memory|OutOfMemoryError|Exhausted heap space)`)},
	{"rust-alloc", "rust", regexp.MustCompile(`memory allocation of \d+ bytes failed`)},
	{"cc-oom", "cc", regexp.MustCompile(`(virtual memory exhausted|cc1plus: out of memory|fatal error: Killed signal terminated program)`)},
	{"gradle-daemon-gone", "gradle", regexp.MustCompile(`Gradle build daemon disappeared unexpectedly`)},
	{"kotlin-daemon-oom", "kotlin", regexp.MustCompile(`(Kotlin daemon|Not enough memory to run compilation)`)},
	{"shell-killed", "shell", regexp.MustCompile(`(^|\s)Killed(\s|$)|exit code 137|exited with code 137|Exit value 137`)},
}

// MatchLine returns the first matching pattern, if any.
func MatchLine(line string) (Pattern, bool) {
	for _, p := range Patterns {
		if p.Re.MatchString(line) {
			return p, true
		}
	}
	return Pattern{}, false
}

// scanner copies r to w while scanning lines for patterns.
func scan(r io.Reader, w io.Writer, onMatch func(Pattern, string)) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			w.Write([]byte(line))
			if p, ok := MatchLine(line); ok {
				onMatch(p, strings.TrimSpace(line))
			}
		}
		if err != nil {
			return
		}
	}
}

// Run executes argv and returns the exit code to propagate. Failures of the
// diagnostic side (event file) never change the command's exit status.
func Run(dir string, argv []string) int {
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "ci-crashlytics run: missing command")
		return 2
	}
	var mu sync.Mutex
	var evs []model.Event
	matches := 0
	onMatch := func(p Pattern, line string) {
		mu.Lock()
		defer mu.Unlock()
		if matches >= 50 {
			return
		}
		matches++
		if len(line) > 300 {
			line = line[:300]
		}
		evs = append(evs, model.Event{T: time.Now().UTC(), Type: model.EventOutputMatch, Message: line,
			Fields: map[string]string{"pattern": p.ID, "runtime": p.Runtime}})
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	cmd.Stdout, cmd.Stderr = outW, errW
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); scan(outR, os.Stdout, onMatch) }()
	go func() { defer wg.Done(); scan(errR, os.Stderr, onMatch) }()

	start := time.Now()
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "ci-crashlytics run: %v\n", err)
		return 127
	}
	sigc := make(chan os.Signal, 4)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		for s := range sigc {
			cmd.Process.Signal(s)
		}
	}()
	werr := cmd.Wait()
	signal.Stop(sigc)
	outW.Close()
	errW.Close()
	wg.Wait()

	code, sig := 0, ""
	var ee *exec.ExitError
	if errors.As(werr, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			sig = ws.Signal().String()
			code = 128 + int(ws.Signal())
		} else {
			code = ee.ExitCode()
		}
	} else if werr != nil {
		code = 1
	}
	exitEv := model.Event{T: time.Now().UTC(), Type: model.EventProcessExit, PID: cmd.Process.Pid, Name: filepath.Base(argv[0]),
		Fields: map[string]string{"exit_code": fmt.Sprint(code), "signal": sig, "duration_ms": fmt.Sprint(time.Since(start).Milliseconds())}}
	mu.Lock()
	evs = append(evs, exitEv)
	mu.Unlock()
	if dir != "" {
		if err := appendEvents(filepath.Join(dir, "wrapper-events.ndjson"), evs); err != nil {
			fmt.Fprintf(os.Stderr, "ci-crashlytics: could not record events (ignored): %v\n", err)
		}
	}
	return code
}

func appendEvents(path string, evs []model.Event) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, e := range evs {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return nil
}
