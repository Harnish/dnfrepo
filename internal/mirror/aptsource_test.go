package mirror

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestParseAptSources(t *testing.T) {
	got, err := ParseAptSources(strings.ReplaceAll(`# comment
types: deb deb-src
URIs: https://deb.example/debian/
Suites: noble noble-updates
Components: main
 contrib
Architectures: amd64 arm64
Signed-By:
 -----BEGIN PGP PUBLIC KEY BLOCK-----
 .
 mQINBF
 -----END PGP PUBLIC KEY BLOCK-----

Types: deb-src
URIs: https://src.example/
Suites: noble
Components: main

Enabled: no
Types: deb
URIs: https://off.example/
Suites: noble
Components: main

Types: deb
URIs: https://b.example/x cdrom:[x]/
Suites: stable
Components: main
Signed-By: /usr/share/keyrings/b.gpg
`, "\n", "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	const key = "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\nmQINBF\n-----END PGP PUBLIC KEY BLOCK-----\n"
	want := []AptSource{
		{UpstreamURL: "https://deb.example/debian/", Suite: "noble", Components: []string{"main", "contrib"}, Arches: []string{"amd64", "arm64"}, GPGKey: key},
		{UpstreamURL: "https://deb.example/debian/", Suite: "noble-updates", Components: []string{"main", "contrib"}, Arches: []string{"amd64", "arm64"}, GPGKey: key},
		{UpstreamURL: "https://b.example/x", Suite: "stable", Components: []string{"main"}, Arches: []string{}, KeyFile: "/usr/share/keyrings/b.gpg"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	for _, bad := range []string{"", "<html>", "deb https://h/d noble main", "Types: deb\nURIs: https://h/\nSuites: ./\n"} { // flat repos have no components
		if s, err := ParseAptSources(bad); err == nil {
			t.Errorf("%q accepted: %+v", bad, s)
		}
	}
}

type fakeWeb map[string]string

func (f fakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := f[r.URL.String()]
	code := 200
	if !ok {
		code = 404
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
}

func TestResolvePPA(t *testing.T) {
	c := &http.Client{Transport: fakeWeb{
		"https://api.launchpad.net/devel/~git-core/+archive/ubuntu/ppa?ws.op=getSigningKeyData": `"-----BEGIN PGP PUBLIC KEY BLOCK-----\nx\n"`,
		"https://api.launchpad.net/devel/ubuntu/series": `{"entries":[
			{"name":"tenacious","active":true,"status":"Active Development"},
			{"name":"stonking","active":true,"status":"Current Stable Release"},
			{"name":"questing","active":false,"status":"Obsolete"},
			{"name":"noble","active":true,"status":"Supported"}]}`,
	}}
	for _, ref := range []string{"ppa:git-core/ppa", " ppa:git-core/ubuntu/ppa\n", "ppa:git-core"} {
		got, err := ResolvePPA(context.Background(), c, ref)
		if err != nil {
			t.Fatalf("%q: %v", ref, err)
		}
		var suites []string
		for _, s := range got {
			suites = append(suites, s.Suite)
			if s.UpstreamURL != "https://ppa.launchpadcontent.net/git-core/ppa/ubuntu/" || !strings.Contains(s.GPGKey, "BEGIN PGP") || !reflect.DeepEqual(s.Components, []string{"main"}) {
				t.Fatalf("%q: %+v", ref, s)
			}
		}
		if !reflect.DeepEqual(suites, []string{"stonking", "noble", "tenacious"}) { // the unreleased one last
			t.Fatalf("%q: suites %v", ref, suites)
		}
	}
	for _, bad := range []string{"ppa:git-core/missing", "ppa:", "ppa:a/../b", "ppa:a/b/c/d", "ppa:a/b?x=1"} {
		if _, err := ResolvePPA(context.Background(), c, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRepoText(t *testing.T) {
	c := &http.Client{Transport: fakeWeb{"https://h/x.repo": "[x]\nbaseurl=https://h/\n"}}
	for in, want := range map[string]string{" https://h/x.repo\n": "[x]\nbaseurl=https://h/\n", "[y]\nbaseurl=https://h/": "[y]\nbaseurl=https://h/"} {
		if got, err := RepoText(context.Background(), c, in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	_, err := RepoText(context.Background(), c, "https://h/gone.repo?token=s3cret")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v", err)
	}
	if _, err := RepoText(context.Background(), c, "https://u:p@h/x.repo"); err == nil {
		t.Fatal("credentials in the URL accepted")
	}
}
