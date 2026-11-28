// Package artifact uploads small zip files as GitHub Actions artifacts (v4
// backend) from a long-running background process.
//
// This mirrors what @actions/artifact v2 does (CreateArtifact -> blob PUT ->
// FinalizeArtifact over Twirp/JSON). These Twirp endpoints are used by the
// official toolkit but are not a documented public API; see
// docs/adr/0002-artifact-checkpoints.md for the risk assessment.
package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const service = "twirp/github.actions.results.api.v1.ArtifactService/"

type Client struct {
	ResultsURL string // ACTIONS_RESULTS_URL
	Token      string // ACTIONS_RUNTIME_TOKEN
	RunID      string // workflow_run_backend_id
	JobID      string // workflow_job_run_backend_id
	HTTP       *http.Client
}

// FromEnv builds a client from the env vars the runner exposes to JS actions.
func FromEnv(getenv func(string) string) (*Client, error) {
	tok, url := getenv("ACTIONS_RUNTIME_TOKEN"), getenv("ACTIONS_RESULTS_URL")
	if tok == "" || url == "" {
		return nil, errors.New("ACTIONS_RUNTIME_TOKEN / ACTIONS_RESULTS_URL not set (collector must be started by the JS action)")
	}
	run, job, err := BackendIDs(tok)
	if err != nil {
		return nil, err
	}
	return &Client{ResultsURL: url, Token: tok, RunID: run, JobID: job, HTTP: &http.Client{Timeout: 20 * time.Second}}, nil
}

// BackendIDs extracts the run/job backend ids from the runtime token's scp
// claim, which contains "Actions.Results:<runBackendId>:<jobBackendId>".
// The token signature is not (and cannot be) verified here.
func BackendIDs(token string) (string, string, error) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", "", errors.New("runtime token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", "", fmt.Errorf("decode token payload: %w", err)
	}
	var claims struct {
		Scp string `json:"scp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", "", fmt.Errorf("parse token claims: %w", err)
	}
	for _, s := range strings.Fields(claims.Scp) {
		p := strings.Split(s, ":")
		if p[0] == "Actions.Results" && len(p) == 3 {
			return p[1], p[2], nil
		}
	}
	return "", "", errors.New("Actions.Results scope not found in runtime token")
}

func (c *Client) call(ctx context.Context, method string, req any) (map[string]any, error) {
	body, _ := json.Marshal(req)
	u := strings.TrimRight(c.ResultsURL, "/") + "/" + service + method
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+c.Token)
	r.Header.Set("User-Agent", "ci-crashlytics")
	resp, err := c.HTTP.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil, &HTTPError{Method: method, Status: resp.StatusCode, Body: truncate(string(rb), 300)}
	}
	out := map[string]any{}
	if len(rb) > 0 {
		if err := json.Unmarshal(rb, &out); err != nil {
			return nil, fmt.Errorf("%s: bad json: %w", method, err)
		}
	}
	return out, nil
}

type HTTPError struct {
	Method string
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("%s: HTTP %d: %s", e.Method, e.Status, e.Body) }

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// field reads a response field that may be camelCase or snake_case.
func field(m map[string]any, primary, alt string) any {
	if v, ok := m[primary]; ok {
		return v
	}
	return m[alt]
}

func (c *Client) ids() map[string]any {
	return map[string]any{"workflow_run_backend_id": c.RunID, "workflow_job_run_backend_id": c.JobID}
}

// Delete removes an artifact of this run by name. A "not found" response is
// treated as success.
func (c *Client) Delete(ctx context.Context, name string) error {
	req := c.ids()
	req["name"] = name
	_, err := c.call(ctx, "DeleteArtifact", req)
	var he *HTTPError
	if errors.As(err, &he) && he.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// Upload creates, uploads and finalizes a zip artifact. retentionDays<=0
// uses the repository default.
func (c *Client) Upload(ctx context.Context, name string, zip []byte, retentionDays int) (string, error) {
	req := c.ids()
	req["name"] = name
	req["version"] = 7                   // value sent by current @actions/artifact
	req["mime_type"] = "application/zip" // required by the backend for version 7 (observed: HTTP 400 without it)
	if retentionDays > 0 {
		req["expires_at"] = time.Now().Add(time.Duration(retentionDays) * 24 * time.Hour).UTC().Format(time.RFC3339)
	}
	cr, err := c.call(ctx, "CreateArtifact", req)
	if err != nil {
		return "", err
	}
	if ok, _ := cr["ok"].(bool); !ok {
		return "", fmt.Errorf("CreateArtifact: not ok: %v", cr)
	}
	signed, _ := field(cr, "signed_upload_url", "signedUploadUrl").(string)
	if signed == "" {
		return "", errors.New("CreateArtifact: no signed upload url")
	}
	pr, err := http.NewRequestWithContext(ctx, http.MethodPut, signed, bytes.NewReader(zip))
	if err != nil {
		return "", err
	}
	pr.ContentLength = int64(len(zip))
	pr.Header.Set("x-ms-blob-type", "BlockBlob")
	pr.Header.Set("Content-Type", "zip")
	resp, err := c.HTTP.Do(pr)
	if err != nil {
		return "", fmt.Errorf("blob upload: %w", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("blob upload: HTTP %d", resp.StatusCode)
	}
	sum := sha256.Sum256(zip)
	fr := c.ids()
	fr["name"] = name
	fr["size"] = strconv.Itoa(len(zip))
	fr["hash"] = "sha256:" + hex.EncodeToString(sum[:])
	fres, err := c.call(ctx, "FinalizeArtifact", fr)
	if err != nil {
		return "", err
	}
	if ok, _ := fres["ok"].(bool); !ok {
		return "", fmt.Errorf("FinalizeArtifact: not ok: %v", fres)
	}
	id := fmt.Sprint(field(fres, "artifact_id", "artifactId"))
	return id, nil
}
