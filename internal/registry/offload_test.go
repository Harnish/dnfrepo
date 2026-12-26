package registry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"dnfrepo/internal/access"
	"dnfrepo/internal/store"
)

func TestLayersCoverEveryPlatform(t *testing.T) {
	r := newTestReg(t)
	base := r.Srv.URL
	a, an, _ := pushArch(t, base, "app", "tmp-a", "amd64", "ci", "ptok")
	b, bn, _ := pushArch(t, base, "app", "tmp-b", "arm64", "ci", "ptok")
	idx := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[`+
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"size":%d,"platform":{"os":"linux","architecture":"amd64"}},`+
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"size":%d,"platform":{"os":"linux","architecture":"arm64"}}]}`, a, an, b, bn))
	if resp, body := do(t, "PUT", base+"/v2/app/manifests/v1", "ci", "ptok", idx, map[string]string{"Content-Type": "application/vnd.oci.image.index.v1+json"}); resp.StatusCode != 201 {
		t.Fatalf("index: %d %s", resp.StatusCode, body)
	}
	for _, tag := range []string{"tmp-a", "tmp-b"} { // only the index names them now
		if err := r.Reg.DeleteTag(context.Background(), "app", tag); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Reg.Layers(context.Background(), "app")
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for _, l := range []string{"layer-apptmp-aamd64", "layer-apptmp-barm64"} {
		sha := strings.TrimPrefix(sha([]byte(l)), "sha256:")
		if got[sha] != int64(len(l)) {
			t.Errorf("layer %s missing from %v", l, got)
		}
		if data, err := os.ReadFile(r.Reg.BlobPath(sha)); err != nil || string(data) != l {
			t.Errorf("BlobPath: %q %v", data, err)
		}
	}
	if got, err := r.Reg.Layers(context.Background(), "ghost"); err != nil || len(got) != 0 {
		t.Fatalf("missing image: %v %v", got, err)
	}
}

func TestBlobRedirectRespectsAccess(t *testing.T) {
	f := newFake()
	f.pushes["ci"] = "ptok"
	f.users["team/priv|alice"] = "utok"
	target := ""
	var asked []string
	reg, err := New(context.Background(), Config{Root: t.TempDir(), Policy: &Policy{Store: f, Throttle: access.NewThrottle()},
		Redirect: func(r *http.Request, image, sha string) string {
			asked = append(asked, r.Method+" "+image+" "+sha)
			if r.Method != "GET" {
				return ""
			}
			return target
		}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(reg.FrontHandler())
	defer srv.Close()
	if _, st := pushImage(t, srv.URL, "team/priv", "v1", "ci", "ptok"); st != 0 {
		t.Fatalf("push %d", st)
	}
	f.rows["team/priv"] = store.RegistryRepo{Name: "team/priv", Mode: store.ModeUsers, Exists: true}
	layer := "layer-team/privv1amd64"
	dg := sha([]byte(layer))
	old := http.DefaultClient.CheckRedirect
	http.DefaultClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer func() { http.DefaultClient.CheckRedirect = old }()
	u := srv.URL + "/v2/team/priv/blobs/" + dg

	asked = nil
	target = "https://bucket.example/x"
	if resp, _ := do(t, "GET", u, "", "", nil, nil); resp.StatusCode != 401 || len(asked) != 0 {
		t.Fatalf("anonymous: %d, redirect asked %v", resp.StatusCode, asked)
	}
	resp, _ := do(t, "GET", u, "alice", "utok", nil, nil)
	if resp.StatusCode != 307 || resp.Header.Get("Location") != target {
		t.Fatalf("granted: %d %v", resp.StatusCode, resp.Header)
	}
	if want := "GET team/priv " + strings.TrimPrefix(dg, "sha256:"); len(asked) != 1 || asked[0] != want {
		t.Fatalf("asked %v", asked)
	}
	if resp, _ := do(t, "HEAD", u, "alice", "utok", nil, nil); resp.StatusCode != 200 {
		t.Fatalf("HEAD: %d", resp.StatusCode)
	}
	target = ""
	if resp, body := do(t, "GET", u, "alice", "utok", nil, map[string]string{"Range": "bytes=6-"}); resp.StatusCode != 206 || string(body) != layer[6:] {
		t.Fatalf("local range: %d %q", resp.StatusCode, body)
	}
}
