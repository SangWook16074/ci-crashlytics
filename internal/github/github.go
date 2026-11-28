// Package github is a minimal REST client for the post-mortem analyzer that
// runs in a separate workflow (workflow_run) on a healthy runner.
package github

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/SangWook16074/ci-crashlytics/internal/analyze"
	"github.com/SangWook16074/ci-crashlytics/internal/wrap"
)

type Client struct {
	API   string // e.g. https://api.github.com
	Token string
	Repo  string // owner/name
	HTTP  *http.Client
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	resp, err := c.raw(ctx, path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) raw(ctx context.Context, path string) (*http.Response, error) {
	u := path
	if !strings.HasPrefix(path, "http") {
		u = strings.TrimRight(c.API, "/") + path
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "ci-crashlytics")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %d: %s", path, resp.StatusCode, b)
	}
	return resp, nil
}

type Job struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	RunnerName  string    `json:"runner_name"`
	HTMLURL     string    `json:"html_url"`
	Steps       []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

func (c *Client) Jobs(ctx context.Context, runID string) ([]Job, error) {
	var all []Job
	for page := 1; page <= 10; page++ {
		var res struct {
			Jobs []Job `json:"jobs"`
		}
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/actions/runs/%s/jobs?filter=latest&per_page=100&page=%d", c.Repo, url.PathEscape(runID), page), &res); err != nil {
			return nil, err
		}
		all = append(all, res.Jobs...)
		if len(res.Jobs) < 100 {
			break
		}
	}
	return all, nil
}

type Artifact struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Expired     bool   `json:"expired"`
	DownloadURL string `json:"archive_download_url"`
}

func (c *Client) Artifacts(ctx context.Context, runID string) ([]Artifact, error) {
	var all []Artifact
	for page := 1; page <= 10; page++ {
		var res struct {
			Artifacts []Artifact `json:"artifacts"`
		}
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/actions/runs/%s/artifacts?per_page=100&page=%d", c.Repo, url.PathEscape(runID), page), &res); err != nil {
			return nil, err
		}
		all = append(all, res.Artifacts...)
		if len(res.Artifacts) < 100 {
			break
		}
	}
	return all, nil
}

func (c *Client) Download(ctx context.Context, a Artifact) ([]byte, error) {
	resp, err := c.raw(ctx, a.DownloadURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

// Annotations of a job's check run (the job id is the check run id).
func (c *Client) Annotations(ctx context.Context, jobID int64) ([]string, error) {
	var res []struct {
		Level   string `json:"annotation_level"`
		Message string `json:"message"`
	}
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/check-runs/%d/annotations", c.Repo, jobID), &res); err != nil {
		return nil, err
	}
	var out []string
	for _, a := range res {
		out = append(out, a.Message)
	}
	return out, nil
}

// Runner-side messages that only appear in the job log (observed on
// GitHub-hosted runners: the check-run annotation just says "The operation was
// canceled.").
var runnerLost = regexp.MustCompile(`(received a shutdown signal|lost communication with the server|Operating system is shutting down|exceeded the maximum execution time)`)

// LogMatches streams a job's log and keeps only lines that match known
// OOM / kill signatures (at most 20). Logs are never stored.
func (c *Client) LogMatches(ctx context.Context, jobID int64) ([]string, error) {
	resp, err := c.raw(ctx, fmt.Sprintf("/repos/%s/actions/jobs/%d/logs", c.Repo, jobID))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return FilterLog(io.LimitReader(resp.Body, 512<<20))
}

var (
	reTimestamp = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[0-9:.]+Z `)
	reCommand   = regexp.MustCompile(`^##\[[a-z-]+\]`)
)

// FilterLog keeps OOM / runner-lost lines from a job log. It skips the
// ci-crashlytics report printed by our own post step, so the analyzer does
// not cite itself as evidence, and strips timestamps and workflow-command
// prefixes so the lines cannot become annotations when re-printed.
func FilterLog(r io.Reader) ([]string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var out []string
	inReport := false
	for sc.Scan() && len(out) < 20 {
		line := reTimestamp.ReplaceAllString(sc.Text(), "")
		t := strings.TrimSpace(line)
		if t == "CI Crashlytics" {
			inReport = true
			continue
		}
		if inReport {
			if strings.HasPrefix(t, "Collector overhead") || strings.HasPrefix(t, "##[group]ci-crashlytics") {
				inReport = false
			}
			continue
		}
		_, ok := wrap.MatchLine(t)
		if !ok {
			ok = runnerLost.MatchString(t)
		}
		if !ok {
			continue
		}
		t = strings.TrimSpace(reCommand.ReplaceAllString(t, ""))
		if len(t) > 300 {
			t = t[:300]
		}
		out = append(out, t)
	}
	return out, sc.Err()
}

// ToJobInfo converts API data for the rule engine.
func ToJobInfo(j Job, workflow string) *analyze.JobInfo {
	ji := &analyze.JobInfo{ID: j.ID, Name: j.Name, Workflow: workflow, Status: j.Status, Conclusion: j.Conclusion,
		StartedAt: j.StartedAt, CompletedAt: j.CompletedAt, RunnerName: j.RunnerName, HTMLURL: j.HTMLURL}
	for _, s := range j.Steps {
		if s.Conclusion == "failure" || s.Conclusion == "cancelled" {
			ji.FailedStep = s.Name
			break
		}
	}
	return ji
}
