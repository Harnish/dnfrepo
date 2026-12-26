package api

import (
	"strings"
	"testing"

	"dnfrepo/internal/offload/s3test"
)

func TestOffloadSettingsAndStatus(t *testing.T) {
	e := newEnv(t)
	(&Offload{Store: e.St}).Routes(e.Mux)
	if w := e.Do("GET", "/api/offload", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}

	e = newEnv(t)
	sv := s3test.New(t).Service(t, e.St)
	(&Offload{Store: e.St, Svc: sv}).Routes(e.Mux)
	(&Repos{Store: e.St, DataDir: t.TempDir(), Offload: sv}).Routes(e.Mux)
	if w := e.DoAnon("GET", "/api/offload", ""); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	w := e.Do("GET", "/api/offload", "")
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, `"healthy":true`) || !strings.Contains(b, `"ready":{"count":0,"bytes":0}`) || strings.Contains(b, "TOPSECRET") {
		t.Fatalf("on: %d %s", w.Code, b)
	}
	e.Do("POST", "/api/repos", `{"slug":"dev","name":"Dev","mode":"public"}`)
	if w := e.Do("PATCH", "/api/repos/dev", `{"offload":true}`); w.Code != 200 {
		t.Fatalf("patch %d %s", w.Code, w.Body)
	}
	e.Do("PATCH", "/api/repos/dev", `{"name":"Dev 2"}`) // omitted: unchanged
	if w := e.Do("GET", "/api/repos/dev", ""); !strings.Contains(w.Body.String(), `"offload":true`) {
		t.Fatalf("%s", w.Body)
	}
}
