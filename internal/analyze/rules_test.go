package analyze

import (
	"strings"
	"testing"
	"time"

	"github.com/SangWook16074/ci-crashlytics/internal/model"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

const totalKB = 16 << 20 // 16 GiB

func u64(v uint64) *uint64 { return &v }

// series builds n samples every 2s with used% going from a to b.
func series(n int, a, b float64, oom0, oom1 uint64) []model.Sample {
	var out []model.Sample
	for i := 0; i < n; i++ {
		f := float64(i) / float64(max(n-1, 1))
		used := a + (b-a)*f
		oom := oom0
		if i == n-1 {
			oom = oom1
		}
		out = append(out, model.Sample{Seq: int64(i + 1), T: t0.Add(time.Duration(i) * 2 * time.Second),
			Mem:     model.MemInfo{TotalKB: totalKB, AvailableKB: uint64(float64(totalKB) * (100 - used) / 100)},
			OOMKill: u64(oom), PSI: &model.PSI{},
			Procs: []model.Proc{{PID: 100, Name: "java", Kind: "gradle-daemon", RSSKB: uint64(float64(totalKB) * used / 200), HeapMax: "-Xmx6g"},
				{PID: 200, Name: "java", Kind: "kotlin-daemon", RSSKB: 1 << 20}},
			CollectorRSSKB: 9000, CollectorCPUms: uint64(i * 10)})
	}
	return out
}

func session() *model.Session {
	return &model.Session{MemTotalKB: totalKB, Capabilities: model.Capabilities{PSI: true, VMStatOOMKill: true, KernelLog: "sudo-dmesg"},
		GitHub: model.GitHubEnv{Workflow: "Android Build", Job: "build"}}
}

func stopEv() model.Event { return model.Event{Type: model.EventStop} }

func exitEv(code, sig string) model.Event {
	return model.Event{Type: model.EventProcessExit, Name: "gradlew", Fields: map[string]string{"exit_code": code, "signal": sig}}
}

func TestScenarios(t *testing.T) {
	cases := []struct {
		name       string
		in         *Input
		failure    string
		confidence string
		mustHave   string // substring in evidence/summary/limitations
	}{
		{"normal build", &Input{Session: session(), Samples: series(30, 20, 30, 0, 0), Events: []model.Event{exitEv("0", ""), stopEv()},
			Job: &JobInfo{Conclusion: "success"}}, NoFailure, Confirmed, ""},
		{"gradual increase, no failure, warns", &Input{Session: session(), Samples: series(60, 40, 90, 0, 0), Events: []model.Event{stopEv()}},
			NoFailure, Unknown, "close to the runner's limit"},
		{"application heap OOM", &Input{Session: session(), Samples: series(20, 30, 40, 0, 0), Events: []model.Event{
			{Type: model.EventOutputMatch, Message: "java.lang.OutOfMemoryError: Java heap space", Fields: map[string]string{"pattern": "jvm-heap"}},
			exitEv("1", ""), stopEv()}}, AppHeapOOM, Confirmed, "Java heap space"},
		{"heap OOM from job log (analyze-run)", &Input{Session: session(), Samples: series(5, 30, 40, 0, 0), Events: []model.Event{stopEv()},
			Job: &JobInfo{Conclusion: "failure", LogMatches: []string{"FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory"}}},
			AppHeapOOM, Confirmed, "heap limit"},
		{"system OOM confirmed by kernel log", &Input{Session: session(), Samples: series(30, 60, 99, 0, 1), Events: []model.Event{
			{Type: model.EventKernelOOM, Name: "java", Fields: map[string]string{"pid": "100", "scope": "global", "anon_rss_kb": "7000000", "invoker": "kotlin"}},
			exitEv("137", "killed"), stopEv()}}, SystemOOM, Confirmed, "Kernel log: OOM kill of java"},
		{"system OOM confirmed by counter only (kernel log unavailable)", &Input{Session: func() *model.Session {
			s := session()
			s.Capabilities.KernelLog = "none"
			return s
		}(), Samples: series(30, 60, 99, 5, 6), Events: []model.Event{exitEv("137", "killed"), stopEv()}},
			SystemOOM, Confirmed, "Kernel log was not readable"},
		{"container OOM", &Input{Session: session(), Samples: func() []model.Sample {
			ss := series(10, 10, 12, 0, 1)
			for i := range ss {
				ss[i].Cgroup = &model.Cgroup{CurrentBytes: 200 << 20, MaxBytes: 256 << 20}
			}
			ss[len(ss)-1].Cgroup.Events = model.CgroupEvents{OOM: 1, OOMKill: 1, Max: 40}
			return ss
		}(), Events: []model.Event{exitEv("137", "killed"), stopEv()}}, ContainerOOM, Confirmed, "oom_kill=1"},
		{"SIGKILL without OOM evidence", &Input{Session: session(), Samples: series(20, 20, 25, 3, 3), Events: []model.Event{exitEv("137", "killed"), stopEv()}},
			KilledNotOOM, Probable, "exited with code 137"},
		{"runner lost while memory critical", &Input{Session: session(), Samples: series(60, 70, 98.5, 0, 0),
			Job: &JobInfo{Conclusion: "failure", CompletedAt: t0.Add(10 * time.Minute), Annotations: []string{"The hosted runner: GitHub Actions 12 lost communication with the server."}}},
			SystemOOM, Probable, "inferred from the last sample"},
		{"runner lost while memory high and rising", &Input{Session: session(), Samples: series(60, 60, 88, 0, 0),
			Job: &JobInfo{Conclusion: "failure", Annotations: []string{"The runner has received a shutdown signal."}}},
			SuspectedOOM, Suspected, "final spike"},
		{"runner lost, memory low", &Input{Session: session(), Samples: series(60, 20, 22, 0, 0),
			Job: &JobInfo{Conclusion: "failure", Annotations: []string{"The hosted runner: X lost communication with the server."}}},
			RunnerLost, Suspected, "not high"},
		{"real hosted-runner OOM: shutdown signal only in job log", &Input{Session: session(), Samples: series(14, 30, 98.6, 0, 0),
			Job: &JobInfo{Conclusion: "failure", Annotations: []string{"The operation was canceled."},
				LogMatches: []string{"##[error]The runner has received a shutdown signal. This can happen when the runner service is stopped, or a manually started runner is canceled."}}},
			SystemOOM, Probable, "shutdown signal"},
		{"manual cancellation is not OOM", &Input{Session: session(), Samples: series(20, 20, 30, 0, 0), Events: []model.Event{exitEv("143", "terminated"), stopEv()},
			Job: &JobInfo{Conclusion: "cancelled", Annotations: []string{"The operation was canceled."}}}, Cancelled, Probable, ""},
		{"timeout", &Input{Session: session(), Samples: series(20, 20, 30, 0, 0), Events: []model.Event{stopEv()},
			Job: &JobInfo{Conclusion: "failure", Annotations: []string{"The job running on runner X has exceeded the maximum execution time of 10 minutes."}}}, Timeout, Confirmed, ""},
		{"ordinary build failure", &Input{Session: session(), Samples: series(20, 20, 30, 0, 0), Events: []model.Event{exitEv("1", ""), stopEv()},
			Job: &JobInfo{Conclusion: "failure"}}, UnknownFailure, Unknown, "ordinary build"},
		{"insufficient evidence (no data at all)", &Input{Job: &JobInfo{Conclusion: "failure"}}, UnknownFailure, Unknown, "No samples"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Analyze(c.in)
			if r.Failure != c.failure || r.Confidence != c.confidence {
				t.Fatalf("got %s/%s want %s/%s\nsummary=%s\nevidence=%v", r.Failure, r.Confidence, c.failure, c.confidence, r.Summary, r.Evidence)
			}
			all := r.Summary + "\n" + strings.Join(r.Evidence, "\n") + "\n" + strings.Join(r.Limitations, "\n") + "\n" + strings.Join(r.Secondary, "\n")
			if c.mustHave != "" && !strings.Contains(all, c.mustHave) {
				t.Fatalf("missing %q in:\n%s", c.mustHave, all)
			}
			var sb strings.Builder
			RenderText(&sb, r)
			RenderMarkdown(&sb, r)
			if err := RenderJSON(&sb, r); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNeverConfirmsOOMFromSingleWeakSignal(t *testing.T) {
	// High memory + exit 137 but counters unavailable: must not be CONFIRMED.
	s := session()
	s.Capabilities.VMStatOOMKill = false
	ss := series(20, 80, 97, 0, 0)
	for i := range ss {
		ss[i].OOMKill = nil
	}
	r := Analyze(&Input{Session: s, Samples: ss, Events: []model.Event{exitEv("137", "killed"), stopEv()}})
	if r.Confidence == Confirmed {
		t.Fatalf("weak signals confirmed OOM: %+v", r)
	}
	if r.Failure != SuspectedOOM {
		t.Fatalf("got %s", r.Failure)
	}
}

func TestRecommendationsMentionGradle(t *testing.T) {
	r := Analyze(&Input{Session: session(), Samples: series(30, 60, 99, 0, 1), Events: []model.Event{stopEv()}})
	if !strings.Contains(strings.Join(r.Recommendations, "\n"), "org.gradle.jvmargs") {
		t.Fatal(r.Recommendations)
	}
	if r.TopAtPeak[0].Kind != "gradle-daemon" {
		t.Fatal(r.TopAtPeak)
	}
}
