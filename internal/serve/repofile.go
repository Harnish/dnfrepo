package serve

import (
	"fmt"
	"net/http"

	"dnfrepo/internal/store"
)

// repoFile writes the dnf .repo definition. It never contains a real token:
// tokens are stored hashed, so users-mode repos get placeholders.
func (d Deps) repoFile(w http.ResponseWriter, r *http.Request, repo store.Repo) {
	name, vars := repo.Name, ""
	for _, v := range repo.MetaVars { // dnf fills these in on the client
		name += " $" + v
		vars += "/$" + v
	}
	s := fmt.Sprintf("[%s]\nname=%s\nbaseurl=%s/r/%s/\nenabled=1\ngpgcheck=0\nrepo_gpgcheck=1\ngpgkey=%s/gpg.key\n",
		repo.Slug, name, d.BaseURL, repo.Slug+vars, d.BaseURL)
	if repo.IsMeta() {
		// a host upgraded before its release is added here must not have every dnf command fail
		s += "skip_if_unavailable=1\n"
	}
	if repo.Mode == store.ModeUsers {
		s += "username=YOUR_USERNAME\npassword=YOUR_TOKEN\n"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.repo"`, repo.Slug))
	w.Write([]byte(s))
}
