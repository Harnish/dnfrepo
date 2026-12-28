package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dnfrepo/internal/store"
)

const fakeKey = "-----BEGIN PGP PUBLIC KEY BLOCK-----\nx\n-----END PGP PUBLIC KEY BLOCK-----\n"

// releaseUpstream serves an empty dnf repo at each of paths ("44/x86_64"); down makes it 500.
func releaseUpstream(t *testing.T, paths ...string) (url string, down *atomic.Bool) {
	t.Helper()
	down = &atomic.Bool{}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	fmt.Fprint(zw, `<?xml version="1.0"?><metadata xmlns="http://linux.duke.edu/metadata/common" packages="0"></metadata>`)
	zw.Close()
	primary := gz.String()
	repomd := fmt.Sprintf(`<repomd xmlns="http://linux.duke.edu/metadata/repo"><data type="primary"><checksum type="sha256">%x</checksum><location href="repodata/primary.xml.gz"/></data></repomd>`, sha256.Sum256([]byte(primary)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", 500)
			return
		}
		dir, file, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/repodata/")
		switch {
		case strings.HasPrefix(r.URL.Path, "/key-"):
			fmt.Fprint(w, fakeKey)
		case slices.Contains(paths, dir) && file == "repomd.xml":
			fmt.Fprint(w, repomd)
		case slices.Contains(paths, dir) && file == "primary.xml.gz":
			fmt.Fprint(w, primary)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, down
}

func jsonBody(v any) string { b, _ := json.Marshal(v); return string(b) }

func slugs(t *testing.T, e *env, meta string) string {
	t.Helper()
	rs, err := e.St.Releases(context.Background(), mkRepoID(t, e, meta))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Slug)
	}
	return strings.Join(out, " ")
}

// idle waits until every release of meta has finished its first sync.
func idle(t *testing.T, e *env, meta string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		rs, _ := e.St.Releases(context.Background(), mkRepoID(t, e, meta))
		busy := false
		for _, r := range rs {
			m, err := e.St.MirrorByRepo(context.Background(), r.ID)
			busy = busy || err != nil || m.State == "running" || m.LastRun == nil
		}
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("releases never synced")
		}
	}
}

func importMeta(t *testing.T, e *env, slug, up, vars string, want int) *httptest.ResponseRecorder {
	t.Helper()
	mkRepo(t, e, slug, "")
	var v map[string]string
	json.Unmarshal([]byte(vars), &v)
	return putMirror(t, e, slug, jsonBody(map[string]any{"vars": v,
		"repo_file": "[f]\nbaseurl=" + up + "/$releasever/$basearch/\n"}), want)
}

func TestImportWithVariablesMakesMetaRepo(t *testing.T) {
	e, _, dir := mirrorEnv(t)
	up, _ := releaseUpstream(t, "44/x86_64", "45/x86_64")
	w := importMeta(t, e, "pv", up, `{"releasever":"44, 45 46","basearch":"x86_64"}`, 200)
	if !strings.Contains(w.Body.String(), `"release":"46"`) || !strings.Contains(w.Body.String(), "404") {
		t.Fatalf("46 not reported: %s", w.Body)
	}
	if got := slugs(t, e, "pv"); got != "pv-44-x86-64 pv-45-x86-64" {
		t.Fatalf("releases %q", got)
	}
	idle(t, e, "pv")
	if m, _ := e.St.MirrorByRepo(context.Background(), mkRepoID(t, e, "pv-45-x86-64")); m.UpstreamURL != up+"/45/x86_64/" || m.LastStatus != "up to date" {
		t.Fatalf("release mirror: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "repos", "pv-44-x86-64")); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Variables []string `json:"meta_vars"`
	}
	json.Unmarshal(e.Do("GET", "/api/repos/pv", "").Body.Bytes(), &got)
	if strings.Join(got.Variables, ",") != "releasever,basearch" {
		t.Fatalf("meta_vars %v", got)
	}
	if w := e.Do("GET", "/api/repos/pv-44-x86-64", ""); !strings.Contains(w.Body.String(), `"meta":"pv"`) || !strings.Contains(w.Body.String(), `"release":"44"`) {
		t.Fatalf("release json: %s", w.Body)
	}
}

func TestImportWithNothingUpstreamChangesNothing(t *testing.T) {
	e, _, _ := mirrorEnv(t)
	up, _ := releaseUpstream(t)
	importMeta(t, e, "pv", up, `{"releasever":"46","basearch":"x86_64"}`, 400)
	r, _ := e.St.RepoBySlug(context.Background(), "pv")
	if _, err := e.St.MirrorByRepo(context.Background(), r.ID); err != store.ErrNotFound || r.IsMeta() {
		t.Fatalf("half-made meta repo: %+v %v", r, err)
	}
	for _, v := range []string{"../x", "4 5/6", "$x"} {
		putMirror(t, e, "pv", jsonBody(map[string]any{"upstream_url": up + "/$releasever/", "vars": map[string]string{"releasever": v}}), 400)
	}
}

func TestAddReleasesAndArches(t *testing.T) {
	e, _, _ := mirrorEnv(t)
	up, down := releaseUpstream(t, "44/x86_64", "44/aarch64", "45/x86_64", "45/aarch64", "46/x86_64")
	importMeta(t, e, "pv", up, `{"releasever":"44","basearch":"x86_64"}`, 200)
	add := func(body string, want int, list string) string {
		t.Helper()
		w := e.Do("POST", "/api/repos/pv/releases", body)
		if w.Code != want || slugs(t, e, "pv") != list {
			t.Fatalf("add %s: %d %s; releases %q", body, w.Code, w.Body, slugs(t, e, "pv"))
		}
		return w.Body.String()
	}
	add(`{"releases":["45"]}`, 201, "pv-44-x86-64 pv-45-x86-64") // arches default to those in use
	add(`{"arches":["aarch64"]}`, 201, "pv-44-aarch64 pv-44-x86-64 pv-45-aarch64 pv-45-x86-64")
	all := "pv-44-aarch64 pv-44-x86-64 pv-45-aarch64 pv-45-x86-64 pv-46-x86-64"
	if b := add(`{"releases":["46"]}`, 201, all); !strings.Contains(b, `"arch":"aarch64"`) { // missing upstream: reported, the other is made
		t.Fatalf("missing arch not reported: %s", b)
	}
	add(`{"releases":["47"]}`, 400, all)
	add(`{"releases":["44"]}`, 409, all)
	add(`{"releases":["a/b"]}`, 400, all)
	add(`{}`, 400, all)
	down.Store(true)
	add(`{"releases":["48"],"arches":["x86_64"]}`, 400, all)
	mkRepo(t, e, "plain", "")
	if w := e.Do("POST", "/api/repos/plain/releases", `{"releases":["1"]}`); w.Code != 409 {
		t.Fatalf("plain repo: %d", w.Code)
	}
	if evs, _ := e.St.ListAudit(context.Background(), mkRepoID(t, e, "pv"), 50); !slices.ContainsFunc(evs, func(a store.AuditEvent) bool {
		return a.Action == "release-added" && a.Detail == "45 x86_64" && a.Actor == "admin@x.org"
	}) {
		t.Fatalf("audit: %+v", evs)
	}
}

func TestMetaSettingsEdit(t *testing.T) {
	e, _, _ := mirrorEnv(t)
	(&RepoUsers{Store: e.St}).Routes(e.Mux)
	up, down := releaseUpstream(t, "44/x86_64", "45/x86_64")
	importMeta(t, e, "pv", up, `{"releasever":"44","basearch":"x86_64"}`, 200)
	idle(t, e, "pv")
	tmpl := up + "/$releasever/$basearch/"
	down.Store(true) // editing the schedule and credentials needs no upstream
	putMirror(t, e, "pv", jsonBody(map[string]any{"upstream_url": tmpl, "username": "bob", "token": secretTok, "exclude": []string{"kde*"},
		"schedule": map[string]any{"frequency": "daily", "time_of_day": "03:00", "timezone": "UTC"}}), 200)
	m, _ := e.St.MirrorByRepo(context.Background(), mkRepoID(t, e, "pv-44-x86-64"))
	if m.UpstreamURL != up+"/44/x86_64/" || m.Username != "bob" || len(m.TokenEnc) == 0 || m.Exclude[0] != "kde*" || m.Schedule.Frequency != "daily" || m.NextRun == nil {
		t.Fatalf("release did not follow: %+v", m)
	}
	down.Store(false)
	putMirror(t, e, "pv", jsonBody(map[string]any{"upstream_url": tmpl, "arches": []string{"x86_64"}}), 400) // would empty other arches
	putMirror(t, e, "pv", jsonBody(map[string]any{"upstream_url": up + "/44/x86_64/"}), 400)                 // no variables
	putMirror(t, e, "pv", jsonBody(map[string]any{"upstream_url": up + "/$releasever/"}), 409)               // variables in use
	// a release's settings are read-only, and so is its place in the meta repo
	for _, c := range [][3]string{
		{"PUT", "/mirror", `{"upstream_url":"https://h/x/"}`}, {"DELETE", "/mirror", ""}, {"PATCH", "", `{"mode":"public"}`},
		{"PATCH", "", `{"offload":true}`}, {"PUT", "/ips", `{"ips":["10.0.0.0/8"]}`}, {"PUT", "/users", `{"user_ids":[]}`}, {"DELETE", "", ""},
	} {
		if w := e.Do(c[0], "/api/repos/pv-44-x86-64"+c[1], c[2]); w.Code != 409 {
			t.Errorf("%s %s on a release: %d %s", c[0], c[1], w.Code, w.Body)
		}
	}
	for _, c := range [][3]string{{"DELETE", "/mirror", ""}, {"POST", "/mirror/sync", ""}, {"DELETE", "", ""}, {"POST", "/sources", `{"kind":"plex"}`}} {
		if w := e.Do(c[0], "/api/repos/pv"+c[1], c[2]); w.Code != 409 {
			t.Errorf("%s %s on the meta repo: %d %s", c[0], c[1], w.Code, w.Body)
		}
	}
}

func TestMetaKeyFetchedPerRelease(t *testing.T) {
	e, _, _ := mirrorEnv(t)
	up, _ := releaseUpstream(t, "44", "45")
	mkRepo(t, e, "pv", "")
	putMirror(t, e, "pv", jsonBody(map[string]any{"vars": map[string]string{"releasever": "44"},
		"repo_file": "[f]\nbaseurl=" + up + "/$releasever/\ngpgkey=" + up + "/key-$releasever\n"}), 400) // the signature is checked, and there is none
	putMirror(t, e, "pv", jsonBody(map[string]any{"vars": map[string]string{"releasever": "44"},
		"repo_file": "[f]\nbaseurl=" + up + "/$releasever/\n"}), 200)
	w := e.Do("GET", "/api/repos/pv/mirror", "")
	if !strings.Contains(w.Body.String(), `/$releasever/"`) {
		t.Fatalf("template: %s", w.Body)
	}
}

func TestDestroyReleases(t *testing.T) {
	e, _, dir := mirrorEnv(t)
	up, _ := releaseUpstream(t, "44/x86_64", "44/aarch64", "45/x86_64", "45/aarch64")
	importMeta(t, e, "pv", up, `{"releasever":"44 45","basearch":"x86_64 aarch64"}`, 200)
	idle(t, e, "pv")
	ctx := context.Background()
	del := func(q string, want int, list string) {
		t.Helper()
		if w := e.Do("DELETE", "/api/repos/pv/releases"+q, ""); w.Code != want || slugs(t, e, "pv") != list {
			t.Fatalf("destroy %s: %d %s; releases %q", q, w.Code, w.Body, slugs(t, e, "pv"))
		}
	}
	all := "pv-44-aarch64 pv-44-x86-64 pv-45-aarch64 pv-45-x86-64"
	del("", 400, all)
	del("?release=99", 404, all)
	// one busy or linked release refuses the whole group
	id := mkRepoID(t, e, "pv-44-x86-64")
	e.St.ClaimMirror(ctx, id)
	del("?release=44", 409, all)
	e.St.FinishMirror(ctx, id, "synced", "", nil)
	mkRepo(t, e, "test", "pv-44-x86-64")
	del("?release=44", 409, all)
	e.Do("PUT", "/api/repos/test/previous", `{"previous":null}`)

	staging := filepath.Join(dir, "staging", fmt.Sprint(id))
	os.MkdirAll(staging, 0o755)
	os.WriteFile(filepath.Join(staging, "left.rpm"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "repos", "pv-44-x86-64", "a.rpm"), []byte("x"), 0o644)
	del("?release=44", 200, "pv-45-aarch64 pv-45-x86-64")
	for _, p := range []string{staging, filepath.Join(dir, "repos", "pv-44-x86-64")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still there", p)
		}
	}
	evs, _ := e.St.ListAudit(ctx, mkRepoID(t, e, "pv"), 50)
	if !slices.ContainsFunc(evs, func(a store.AuditEvent) bool {
		return a.Action == "release-destroyed" && a.Detail == "44 x86_64" && a.Actor == "admin@x.org"
	}) {
		t.Errorf("audit: %+v", evs)
	}
	del("?arch=aarch64", 200, "pv-45-x86-64")
	del("?release=45&arch=x86_64", 200, "")
	if w := e.Do("POST", "/api/repos/pv/releases", `{"releases":["44"]}`); w.Code != 400 || !strings.Contains(w.Body.String(), "basearch") {
		t.Fatalf("no arch in use: %d %s", w.Code, w.Body)
	}
	if w := e.Do("POST", "/api/repos/pv/releases", `{"releases":["44"],"arches":["x86_64"]}`); w.Code != 201 {
		t.Fatalf("add again: %d %s", w.Code, w.Body)
	}
	idle(t, e, "pv")
	del("?release=44", 200, "")
	if w := e.Do("DELETE", "/api/repos/pv", ""); w.Code != 200 {
		t.Fatalf("delete empty meta: %d %s", w.Code, w.Body)
	}
	if w := e.DoAnon("DELETE", "/api/repos/pv/releases?release=44", ""); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
}
