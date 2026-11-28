package analyze

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/SangWook16074/ci-crashlytics/internal/model"
)

// Input is everything the rule engine looks at.
type Input struct {
	Session    *model.Session
	Checkpoint *model.Checkpoint
	Samples    []model.Sample
	Events     []model.Event
	Job        *JobInfo // nil when analyzing locally without GitHub metadata
	Source     string   // "local" | "artifact:<name>"
}

// JobInfo comes from the GitHub REST API (analyze-run) and is optional.
type JobInfo struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Workflow    string    `json:"workflow,omitempty"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	RunnerName  string    `json:"runner_name"`
	FailedStep  string    `json:"failed_step,omitempty"`
	Annotations []string  `json:"annotations,omitempty"`
	LogMatches  []string  `json:"log_matches,omitempty"` // OOM-pattern lines found in job logs
	HTMLURL     string    `json:"html_url,omitempty"`
}

// LoadDir reads a collector state dir (local post-step analysis).
func LoadDir(dir string) (*Input, error) {
	in := &Input{Source: "local"}
	if b, err := os.ReadFile(filepath.Join(dir, "session.json")); err == nil {
		var s model.Session
		if json.Unmarshal(b, &s) == nil {
			in.Session = &s
		}
	}
	// Prefer the newest checkpoint zip (has events), fall back to the raw files.
	if b, err := os.ReadFile(filepath.Join(dir, "checkpoint.zip")); err == nil {
		z, err := LoadZip(b)
		if err == nil {
			z.Source = "local"
			// local samples.ndjson may be longer than the ring; use it if bigger.
			if f, err := os.Open(filepath.Join(dir, "samples.ndjson")); err == nil {
				var full []model.Sample
				decodeND(f, func(d *json.Decoder) error {
					var s model.Sample
					err := d.Decode(&s)
					full = append(full, s)
					return err
				})
				f.Close()
				if len(full) > len(z.Samples) {
					z.Samples = full
				}
			}
			mergeWrapper(dir, z)
			return z, nil
		}
	}
	if f, err := os.Open(filepath.Join(dir, "samples.ndjson")); err == nil {
		decodeND(f, func(d *json.Decoder) error {
			var s model.Sample
			err := d.Decode(&s)
			in.Samples = append(in.Samples, s)
			return err
		})
		f.Close()
	}
	mergeWrapper(dir, in)
	if in.Session == nil && len(in.Samples) == 0 {
		return nil, errors.New("no collector data in " + dir)
	}
	return in, nil
}

func mergeWrapper(dir string, in *Input) {
	f, err := os.Open(filepath.Join(dir, "wrapper-events.ndjson"))
	if err != nil {
		return
	}
	defer f.Close()
	seen := map[string]bool{}
	for _, e := range in.Events {
		seen[e.T.String()+e.Type+e.Message] = true
	}
	decodeND(f, func(d *json.Decoder) error {
		var e model.Event
		err := d.Decode(&e)
		if err == nil && !seen[e.T.String()+e.Type+e.Message] {
			in.Events = append(in.Events, e)
		}
		return err
	})
	sort.SliceStable(in.Events, func(i, j int) bool { return in.Events[i].T.Before(in.Events[j].T) })
}

// LoadZip parses one checkpoint zip (as uploaded / downloaded).
func LoadZip(b []byte) (*Input, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	in := &Input{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		switch f.Name {
		case "checkpoint.json":
			var c model.Checkpoint
			if json.NewDecoder(rc).Decode(&c) == nil {
				in.Checkpoint = &c
			}
		case "session.json":
			var s model.Session
			if json.NewDecoder(rc).Decode(&s) == nil {
				in.Session = &s
			}
		case "samples.ndjson":
			decodeND(rc, func(d *json.Decoder) error {
				var s model.Sample
				err := d.Decode(&s)
				if err == nil {
					in.Samples = append(in.Samples, s)
				}
				return err
			})
		case "events.ndjson", "wrapper-events.ndjson":
			decodeND(rc, func(d *json.Decoder) error {
				var e model.Event
				err := d.Decode(&e)
				if err == nil {
					in.Events = append(in.Events, e)
				}
				return err
			})
		}
		rc.Close()
	}
	if in.Session == nil {
		return nil, errors.New("checkpoint has no session.json")
	}
	sort.SliceStable(in.Events, func(i, j int) bool { return in.Events[i].T.Before(in.Events[j].T) })
	return in, nil
}

func decodeND(r io.Reader, each func(*json.Decoder) error) {
	d := json.NewDecoder(bufio.NewReader(r))
	for d.More() {
		if err := each(d); err != nil {
			return
		}
	}
}

// Newest picks the checkpoint with the latest LastSample (A/B slots).
func Newest(ins []*Input) *Input {
	var best *Input
	for _, in := range ins {
		if best == nil || lastT(in).After(lastT(best)) {
			best = in
		}
	}
	return best
}

func lastT(in *Input) time.Time {
	if len(in.Samples) > 0 {
		return in.Samples[len(in.Samples)-1].T
	}
	if in.Checkpoint != nil {
		return in.Checkpoint.LastSample
	}
	return time.Time{}
}
