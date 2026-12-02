package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"dnfrepo/internal/pipeline"
	"dnfrepo/internal/scan"
)

// scanEnv: package scanning fails any file containing "other".
func scanEnv(t *testing.T) (*env, *scan.Service) {
	e := newEnv(t)
	dir := t.TempDir()
	pub := nopPub{dir}
	sv := &scan.Service{Store: e.St, RepoDir: pub.RepoDir,
		Packages: scan.NewRunner(`sh -c "if grep -q other $0; then echo CVE-9; exit 1; fi" {file}`, 5*time.Second)}
	pl := &pipeline.Service{Store: e.St, Publisher: pub, MaxBytes: 1 << 20, Scan: sv}
	(&Repos{Store: e.St, DataDir: dir}).Routes(e.Mux)
	pk := &Packages{Pipeline: pl, Actor: func(*http.Request) string { return "admin@x.org" }}
	pk.Routes(e.Mux)
	pk.RoutesPromote(e.Mux)
	(&Scans{Store: e.St, Scan: sv}).Routes(e.Mux)
	return e, sv
}

func TestScanStatusAndRepoPolicyViaAPI(t *testing.T) {
	e, sv := scanEnv(t)
	if w := e.Do("GET", "/api/scan", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"packages":true`) || !strings.Contains(w.Body.String(), `"images":false`) {
		t.Fatalf("config %d %s", w.Code, w.Body)
	}
	e.Do("POST", "/api/repos", `{"slug":"dev","name":"Dev","mode":"public"}`)
	if w := e.Do("PATCH", "/api/repos/dev", `{"scan_block_ingest":true}`); w.Code != 200 {
		t.Fatalf("patch %d %s", w.Code, w.Body)
	}
	if w := e.Do("GET", "/api/repos/dev", ""); !strings.Contains(w.Body.String(), `"scan_block_ingest":true`) || !strings.Contains(w.Body.String(), `"scan_block_promotion":false`) {
		t.Fatalf("repo %s", w.Body)
	}
	bad, _ := os.ReadFile("../rpmmeta/testdata/other-2.0-1.noarch.rpm")
	if w := upload(e, "dev", "other-2.0-1.noarch.rpm", bad); w.Code != 422 || !strings.Contains(w.Body.String(), "scan") {
		t.Fatalf("blocked upload %d %s", w.Code, w.Body)
	}
	e.Do("PATCH", "/api/repos/dev", `{"scan_block_ingest":false}`)
	if w := upload(e, "dev", "other-2.0-1.noarch.rpm", bad); w.Code != 201 {
		t.Fatalf("unblocked upload %d %s", w.Code, w.Body)
	}
	var pk []struct {
		SHA256 string `json:"sha256"`
		Scan   string `json:"scan"`
	}
	json.Unmarshal(e.Do("GET", "/api/repos/dev/packages", "").Body.Bytes(), &pk)
	if len(pk) != 1 || pk[0].Scan != "fail" { // scanned when it was refused; the result is reused
		t.Fatalf("list %+v", pk)
	}
	w := e.Do("GET", "/api/scans/sha256:"+pk[0].SHA256, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "CVE-9") {
		t.Fatalf("detail %d %s", w.Code, w.Body)
	}
	if w := e.Do("POST", "/api/repos/dev/scan", `{}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"queued":1`) {
		t.Fatalf("rescan %d %s", w.Code, w.Body)
	}
	json.Unmarshal(e.Do("GET", "/api/repos/dev/packages", "").Body.Bytes(), &pk)
	if pk[0].Scan != "pending" {
		t.Fatalf("after rescan %+v", pk)
	}
	sv.Drain(t.Context())
	if w := e.Do("GET", "/api/scans/sha256:nope", ""); w.Code != 404 {
		t.Fatalf("unknown digest %d", w.Code)
	}
}

func TestPromotionBlockedIs409(t *testing.T) {
	e, _ := scanEnv(t)
	e.Do("POST", "/api/repos", `{"slug":"dev","name":"Dev","mode":"public"}`)
	e.Do("POST", "/api/repos", `{"slug":"prod","name":"Prod","mode":"public","previous":"dev"}`)
	e.Do("PATCH", "/api/repos/prod", `{"scan_block_promotion":true}`)
	rpm, _ := os.ReadFile("../rpmmeta/testdata/hello-1.2.3-4.noarch.rpm")
	upload(e, "dev", "hello-1.2.3-4.noarch.rpm", rpm)
	if w := e.Do("POST", "/api/repos/dev/promote", `{"filenames":["hello-1.2.3-4.noarch.rpm"]}`); w.Code != 409 || !strings.Contains(w.Body.String(), "pending") {
		t.Fatalf("promote %d %s", w.Code, w.Body)
	}
}

func TestRescanWithScanningOff(t *testing.T) {
	e := newEnv(t)
	(&Repos{Store: e.St, DataDir: t.TempDir()}).Routes(e.Mux)
	(&Scans{Store: e.St}).Routes(e.Mux)
	e.Do("POST", "/api/repos", `{"slug":"dev","name":"Dev","mode":"public"}`)
	if w := e.Do("POST", "/api/repos/dev/scan", `{}`); w.Code != 409 {
		t.Fatalf("rescan without scanner %d %s", w.Code, w.Body)
	}
}
