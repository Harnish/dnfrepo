package serve

import (
	_ "embed"
	"html/template"
	"net/http"
	"strings"

	"dnfrepo/internal/store"
)

//go:embed templates/meta.html
var metaSrc string

var metaTmpl = template.Must(template.New("meta").Parse(metaSrc))

// meta serves a meta repo: its .repo file, the list of releases, and each release's files
// under <release>/, <arch>/ or <release>/<arch>/, as its MetaVars say.
func (d Deps) meta(w http.ResponseWriter, r *http.Request, repo store.Repo, p string) {
	switch p {
	case "":
		d.metaList(w, r, repo)
		return
	case repo.Slug + ".repo":
		d.repoFile(w, r, repo)
		return
	}
	n := len(repo.MetaVars)
	parts := strings.SplitN(p, "/", n+1)
	if len(parts) < n {
		http.NotFound(w, r)
		return
	}
	var release, arch string
	for i, v := range repo.MetaVars {
		if v == "releasever" {
			release = parts[i]
		} else {
			arch = parts[i]
		}
	}
	rel, err := d.Store.ReleaseRepo(r.Context(), repo.ID, release, arch)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if len(parts) == n { // the browse page's links are relative
		http.Redirect(w, r, "/r/"+repo.Slug+"/"+p+"/", http.StatusMovedPermanently)
		return
	}
	d.repo(w, r, rel, parts[n])
}

func (d Deps) metaList(w http.ResponseWriter, r *http.Request, repo store.Repo) {
	rels, err := d.Store.Releases(r.Context(), repo.ID)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	var paths []string
	for _, rel := range rels {
		paths = append(paths, strings.Trim(rel.Release+"/"+rel.Arch, "/")+"/")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	metaTmpl.Execute(w, map[string]any{"Repo": repo, "Paths": paths})
}
