package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func fakeToken(scp string) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	p := base64.RawURLEncoding.EncodeToString([]byte(`{"scp":"` + scp + `"}`))
	return h + "." + p + ".sig"
}

func TestBackendIDs(t *testing.T) {
	run, job, err := BackendIDs(fakeToken("Actions.ExampleScope Actions.Results:run-uuid:job-uuid"))
	if err != nil || run != "run-uuid" || job != "job-uuid" {
		t.Fatal(run, job, err)
	}
	if _, _, err := BackendIDs(fakeToken("Actions.Other")); err == nil {
		t.Fatal("expected error")
	}
}

func TestUploadProtocol(t *testing.T) {
	var mu sync.Mutex
	calls := []string{}
	var blob []byte
	var finalize map[string]any
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			if r.Header.Get("x-ms-blob-type") != "BlockBlob" {
				w.WriteHeader(400)
				return
			}
			blob, _ = io.ReadAll(r.Body)
			calls = append(calls, "PUT")
			w.WriteHeader(201)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		calls = append(calls, method)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["workflow_run_backend_id"] != "R" || body["workflow_job_run_backend_id"] != "J" {
			w.WriteHeader(400)
			return
		}
		switch method {
		case "DeleteArtifact":
			w.WriteHeader(404)
			w.Write([]byte(`{"code":"not_found"}`))
		case "CreateArtifact":
			if body["mime_type"] != "application/zip" || body["version"] != float64(7) {
				w.WriteHeader(400)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "signed_upload_url": srv.URL + "/blob?sig=x"})
		case "FinalizeArtifact":
			finalize = body
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "artifact_id": "123"})
		}
	}))
	defer srv.Close()
	c := &Client{ResultsURL: srv.URL + "/", Token: "tok", RunID: "R", JobID: "J", HTTP: srv.Client()}
	if err := c.Delete(context.Background(), "x-a"); err != nil {
		t.Fatal(err)
	}
	data := []byte("PK-zip-bytes")
	id, err := c.Upload(context.Background(), "x-a", data, 7)
	if err != nil || id != "123" {
		t.Fatal(id, err)
	}
	if strings.Join(calls, ",") != "DeleteArtifact,CreateArtifact,PUT,FinalizeArtifact" {
		t.Fatal(calls)
	}
	sum := sha256.Sum256(data)
	if string(blob) != string(data) || finalize["hash"] != "sha256:"+hex.EncodeToString(sum[:]) || finalize["size"] != "12" {
		t.Fatalf("%s %v", blob, finalize)
	}
}
