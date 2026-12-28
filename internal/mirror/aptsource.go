package mirror

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"dnfrepo/internal/debmeta"
)

// AptSource is one apt archive suite an admin can mirror, read from a .sources file or a PPA.
type AptSource struct {
	UpstreamURL string   `json:"upstream_url"`
	Suite       string   `json:"suite"`
	Components  []string `json:"components"`
	Arches      []string `json:"arches"`   // empty: the source does not say
	GPGKey      string   `json:"gpg_key"`  // armored; "" when the source carries none
	KeyFile     string   `json:"key_file"` // Signed-By path on the client, which we cannot read
}

// RepoText returns s, or the file behind it when s is just an http(s) URL.
func RepoText(ctx context.Context, c *http.Client, s string) (string, error) {
	u := strings.TrimSpace(s)
	if !isHTTP(u) || strings.ContainsAny(u, " \t\r\n") {
		return s, nil
	}
	if p, err := url.Parse(u); err != nil || p.Host == "" || p.User != nil {
		return "", errors.New("the file's URL must be http or https without embedded credentials")
	}
	b, err := fetch(ctx, c, u)
	return string(b), err
}

// ParseAptSources reads a deb822 .sources file: one AptSource per enabled binary entry, URI and suite.
func ParseAptSources(text string) ([]AptSource, error) {
	none := errors.New("no usable entry: a .sources file needs Types: deb, an http(s) URIs, Suites and Components (one-line \"deb ...\" entries are not supported)")
	st, err := debmeta.ParseStanzas(strings.NewReader(text))
	if err != nil {
		return nil, none
	}
	var out []AptSource
	for _, s := range st {
		f := map[string]string{} // field names are case-insensitive
		for k, v := range s.Fields {
			f[strings.ToLower(k)] = v
		}
		words := func(k string) []string { return append([]string{}, strings.Fields(f[k])...) }
		isDeb := false
		for _, t := range words("types") {
			isDeb = isDeb || t == "deb"
		}
		switch strings.ToLower(f["enabled"]) {
		case "no", "false", "without", "off", "disable":
			isDeb = false
		}
		if !isDeb || len(words("components")) == 0 {
			continue
		}
		key, keyFile := "", ""
		if v := f["signed-by"]; strings.Contains(v, "-----BEGIN PGP") {
			var ls []string
			for _, l := range strings.Split(strings.TrimSpace(v), "\n") {
				if l = strings.TrimSpace(l); l == "." { // deb822 for an empty line
					l = ""
				}
				ls = append(ls, l)
			}
			key = strings.Join(ls, "\n") + "\n"
		} else {
			keyFile = v
		}
		for _, u := range words("uris") {
			if !isHTTP(u) {
				continue
			}
			for _, suite := range words("suites") {
				out = append(out, AptSource{UpstreamURL: u, Suite: suite, Components: words("components"), Arches: words("architectures"), GPGKey: key, KeyFile: keyFile})
			}
		}
	}
	if len(out) == 0 {
		return nil, none
	}
	return out, nil
}

const launchpadAPI = "https://api.launchpad.net/devel/"

var ppaRe = regexp.MustCompile(`^ppa:([a-z0-9][a-z0-9+.-]*)(?:(?:/ubuntu)?/([A-Za-z0-9][A-Za-z0-9+.-]*))?$`)

// IsPPA reports whether s names a Launchpad PPA (ppa:user/name).
func IsPPA(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), "ppa:") }

// ResolvePPA asks Launchpad for a PPA's signing key and returns one AptSource per supported Ubuntu
// release, the development release last. A PPA may have no packages for some of them.
func ResolvePPA(ctx context.Context, c *http.Client, ref string) ([]AptSource, error) {
	m := ppaRe.FindStringSubmatch(strings.TrimSpace(ref))
	if m == nil {
		return nil, errors.New("a PPA is written ppa:user/ppa-name")
	}
	user, name := m[1], m[2]
	if name == "" {
		name = "ppa" // what add-apt-repository assumes
	}
	var key string
	if err := launchpad(ctx, c, "~"+user+"/+archive/ubuntu/"+name+"?ws.op=getSigningKeyData", &key); err != nil {
		return nil, fmt.Errorf("no public PPA %s/%s with a signing key on Launchpad: %w", user, name, err)
	}
	var series struct {
		Entries []struct {
			Name, Status string
			Active       bool
		}
	}
	if err := launchpad(ctx, c, "ubuntu/series", &series); err != nil {
		return nil, fmt.Errorf("list Ubuntu releases: %w", err)
	}
	var out, dev []AptSource
	for _, s := range series.Entries {
		if !s.Active {
			continue
		}
		a := AptSource{UpstreamURL: "https://ppa.launchpadcontent.net/" + user + "/" + name + "/ubuntu/", Suite: s.Name,
			Components: []string{"main"}, Arches: []string{}, GPGKey: key}
		if s.Status == "Supported" || s.Status == "Current Stable Release" {
			out = append(out, a)
		} else {
			dev = append(dev, a)
		}
	}
	if out = append(out, dev...); len(out) == 0 {
		return nil, errors.New("Launchpad lists no supported Ubuntu release")
	}
	return out, nil
}

func launchpad(ctx context.Context, c *http.Client, path string, v any) error {
	b, err := fetch(ctx, c, launchpadAPI+path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
