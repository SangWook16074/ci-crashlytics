// Command ci-crashlytics: crash diagnostics for CI runners.
//
//	ci-crashlytics collect  --dir DIR [--upload]        background sampler
//	ci-crashlytics run      --dir DIR -- <cmd> [args]   optional command wrapper
//	ci-crashlytics analyze  --dir DIR | ZIP...          local diagnosis
//	ci-crashlytics analyze-run --repo o/r --run-id N    post-mortem from artifacts
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"encoding/json"

	"github.com/SangWook16074/ci-crashlytics/internal/analyze"
	"github.com/SangWook16074/ci-crashlytics/internal/collector"
	gh "github.com/SangWook16074/ci-crashlytics/internal/github"
	"github.com/SangWook16074/ci-crashlytics/internal/wrap"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "collect":
		os.Exit(cmdCollect(os.Args[2:]))
	case "run":
		os.Exit(cmdRun(os.Args[2:]))
	case "analyze":
		os.Exit(cmdAnalyze(os.Args[2:]))
	case "analyze-run":
		os.Exit(cmdAnalyzeRun(os.Args[2:]))
	case "version", "--version":
		fmt.Println(collector.Version)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: ci-crashlytics {collect|run|analyze|analyze-run|version} [flags]")
}

func defaultDir() string {
	if d := os.Getenv("CI_CRASHLYTICS_DIR"); d != "" {
		return d
	}
	if t := os.Getenv("RUNNER_TEMP"); t != "" {
		return filepath.Join(t, "ci-crashlytics")
	}
	return filepath.Join(os.TempDir(), "ci-crashlytics")
}

func cmdCollect(args []string) int {
	fs := flag.NewFlagSet("collect", flag.ExitOnError)
	var cfg collector.Config
	fs.StringVar(&cfg.Dir, "dir", defaultDir(), "state directory")
	fs.DurationVar(&cfg.Interval, "interval", 2*time.Second, "sampling interval")
	fs.IntVar(&cfg.TopN, "top", 10, "processes recorded per sample")
	fs.IntVar(&cfg.MaxSamples, "max-samples", 900, "samples kept in each checkpoint (ring buffer)")
	fs.DurationVar(&cfg.CheckpointInterval, "checkpoint-interval", 15*time.Second, "artifact checkpoint interval")
	fs.DurationVar(&cfg.PressureCheckpoint, "pressure-checkpoint-interval", 4*time.Second, "checkpoint interval under memory pressure")
	fs.Float64Var(&cfg.WarnPct, "warning-threshold", 85, "memory used %% that counts as pressure")
	fs.StringVar(&cfg.ArtifactPrefix, "artifact-prefix", "ci-crashlytics", "artifact name prefix")
	fs.IntVar(&cfg.RetentionDays, "retention-days", 7, "artifact retention (0 = repo default)")
	fs.BoolVar(&cfg.Upload, "upload", false, "upload checkpoints as artifacts (needs ACTIONS_RUNTIME_TOKEN)")
	fs.StringVar(&cfg.KernelLog, "kernel-log", "auto", "auto|dmesg|sudo|off")
	fs.Parse(args)
	c, err := collector.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ci-crashlytics collect: %v\n", err)
		return 1
	}
	os.WriteFile(filepath.Join(cfg.Dir, "collector.pid"), []byte(fmt.Sprint(os.Getpid())), 0o600)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := c.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "ci-crashlytics collect: %v\n", err)
		return 1
	}
	return 0
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dir := fs.String("dir", defaultDir(), "state directory")
	fs.Parse(args)
	return wrap.Run(*dir, fs.Args())
}

func render(w io.Writer, format string, r analyze.Report) {
	switch format {
	case "json":
		analyze.RenderJSON(w, r)
	case "markdown", "md":
		analyze.RenderMarkdown(w, r)
	default:
		analyze.RenderText(w, r)
	}
}

func cmdAnalyze(args []string) int {
	fs := flag.NewFlagSet("analyze", flag.ExitOnError)
	dir := fs.String("dir", "", "collector state directory")
	format := fs.String("format", "text", "text|markdown|json")
	jobJSON := fs.String("job", "", "optional JobInfo JSON file")
	out := fs.String("out", "", "write to file instead of stdout (appends)")
	fs.Parse(args)
	var in *analyze.Input
	var err error
	if *dir != "" {
		in, err = analyze.LoadDir(*dir)
	} else if fs.NArg() > 0 {
		var ins []*analyze.Input
		for _, p := range fs.Args() {
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				err = rerr
				break
			}
			z, zerr := analyze.LoadZip(b)
			if zerr != nil {
				fmt.Fprintf(os.Stderr, "skip %s: %v\n", p, zerr)
				continue
			}
			ins = append(ins, z)
		}
		if in = analyze.Newest(ins); in == nil && err == nil {
			err = fmt.Errorf("no usable checkpoint")
		}
	} else {
		in, err = analyze.LoadDir(defaultDir())
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ci-crashlytics analyze: %v\n", err)
		return 1
	}
	if *jobJSON != "" {
		b, err := os.ReadFile(*jobJSON)
		if err == nil {
			var j analyze.JobInfo
			if json.Unmarshal(b, &j) == nil {
				in.Job = &j
			}
		}
	}
	w := io.Writer(os.Stdout)
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ci-crashlytics analyze: %v\n", err)
			return 1
		}
		defer f.Close()
		w = f
	}
	render(w, *format, analyze.Analyze(in))
	return 0
}

func cmdAnalyzeRun(args []string) int {
	fs := flag.NewFlagSet("analyze-run", flag.ExitOnError)
	repo := fs.String("repo", os.Getenv("GITHUB_REPOSITORY"), "owner/repo")
	runID := fs.String("run-id", "", "workflow run id to analyze")
	workflow := fs.String("workflow", "", "workflow name (display only)")
	prefix := fs.String("artifact-prefix", "ci-crashlytics", "artifact name prefix")
	all := fs.Bool("all-jobs", false, "also report successful jobs")
	summary := fs.String("summary", os.Getenv("GITHUB_STEP_SUMMARY"), "markdown output file (appends)")
	jsonOut := fs.String("json-out", "", "write JSON reports to this file")
	fs.Parse(args)
	token := os.Getenv("GITHUB_TOKEN")
	if *repo == "" || *runID == "" || token == "" {
		fmt.Fprintln(os.Stderr, "analyze-run: --repo, --run-id and GITHUB_TOKEN are required")
		return 2
	}
	api := os.Getenv("GITHUB_API_URL")
	if api == "" {
		api = "https://api.github.com"
	}
	c := &gh.Client{API: api, Token: token, Repo: *repo, HTTP: &http.Client{Timeout: 60 * time.Second}}
	ctx := context.Background()
	jobs, err := c.Jobs(ctx, *runID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "analyze-run: jobs: %v\n", err)
		return 1
	}
	arts, err := c.Artifacts(ctx, *runID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "analyze-run: artifacts: %v\n", err)
		return 1
	}
	byRunner := map[string][]*analyze.Input{}
	for _, a := range arts {
		if a.Expired || !strings.HasPrefix(a.Name, *prefix+"-") {
			continue
		}
		b, err := c.Download(ctx, a)
		if err != nil {
			fmt.Fprintf(os.Stderr, "download %s: %v\n", a.Name, err)
			continue
		}
		in, err := analyze.LoadZip(b)
		if err != nil {
			fmt.Fprintf(os.Stderr, "parse %s: %v\n", a.Name, err)
			continue
		}
		in.Source = "artifact:" + a.Name
		byRunner[in.Session.GitHub.RunnerName] = append(byRunner[in.Session.GitHub.RunnerName], in)
	}
	var reports []analyze.Report
	var md strings.Builder
	for _, j := range jobs {
		failed := j.Conclusion != "success" && j.Conclusion != "skipped" && j.Conclusion != ""
		in := analyze.Newest(byRunner[j.RunnerName])
		if !failed && !*all {
			continue
		}
		if in == nil {
			if !failed {
				continue
			}
			in = &analyze.Input{Source: "none"}
		}
		in.Job = gh.ToJobInfo(j, *workflow)
		if anns, err := c.Annotations(ctx, j.ID); err == nil {
			in.Job.Annotations = anns
		} else {
			fmt.Fprintf(os.Stderr, "annotations %d: %v\n", j.ID, err)
		}
		if failed {
			if m, err := c.LogMatches(ctx, j.ID); err == nil {
				in.Job.LogMatches = m
			} else {
				fmt.Fprintf(os.Stderr, "logs %d (may be unavailable when the runner was lost): %v\n", j.ID, err)
			}
		}
		r := analyze.Analyze(in)
		if in.Source == "none" {
			r.Limitations = append(r.Limitations, "No ci-crashlytics checkpoint was found for this job (collector not installed, or it died before the first upload).")
		}
		reports = append(reports, r)
		analyze.RenderText(os.Stdout, r)
		analyze.RenderMarkdown(&md, r)
	}
	if len(reports) == 0 {
		fmt.Println("ci-crashlytics: no failed jobs to analyze.")
		md.WriteString("## CI Crashlytics\n\nNo failed jobs to analyze.\n")
	}
	if *summary != "" {
		if f, err := os.OpenFile(*summary, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			f.WriteString(md.String())
			f.Close()
		}
	}
	if *jsonOut != "" {
		b, _ := json.MarshalIndent(reports, "", "  ")
		os.WriteFile(*jsonOut, b, 0o644)
	}
	return 0
}
