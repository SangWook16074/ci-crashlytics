// fakeresults is a local stand-in for the GitHub Actions Results service
// (artifact Twirp API + blob storage). It is used ONLY by test/docker to
// measure how much data survives when the "runner" is killed. It accepts any
// token and keeps the latest blob per artifact name in -dir.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func main() {
	addr := flag.String("addr", ":18080", "listen address")
	dir := flag.String("dir", "fakeresults-data", "storage dir")
	flag.Parse()
	os.MkdirAll(*dir, 0o755)
	var mu sync.Mutex
	pending := map[string][]byte{}
	logf, _ := os.OpenFile(filepath.Join(*dir, "receipts.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	http.HandleFunc("/blob/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/blob/")
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		pending[name] = b
		mu.Unlock()
		w.WriteHeader(201)
	})
	http.HandleFunc("/twirp/github.actions.results.api.v1.ArtifactService/", func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		name, _ := body["name"].(string)
		switch method {
		case "DeleteArtifact":
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "CreateArtifact":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "signed_upload_url": "http://" + r.Host + "/blob/" + name})
		case "FinalizeArtifact":
			mu.Lock()
			b := pending[name]
			mu.Unlock()
			os.WriteFile(filepath.Join(*dir, name+".zip"), b, 0o644)
			fmt.Fprintf(logf, "%s finalize %s bytes=%d\n", time.Now().UTC().Format(time.RFC3339Nano), name, len(b))
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "artifact_id": "1"})
		default:
			w.WriteHeader(404)
		}
	})
	log.Fatal(http.ListenAndServe(*addr, nil))
}
