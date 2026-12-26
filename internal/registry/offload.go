package registry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/distribution/distribution/v3"
	"github.com/distribution/distribution/v3/registry/storage/driver"
	storagemiddleware "github.com/distribution/distribution/v3/registry/storage/driver/middleware"
	digest "github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

const redirectName = "dnfrepo-offload"

// RedirectFunc returns where to send the download of an image's blob, or "" to serve it here.
type RedirectFunc func(r *http.Request, image, sha256hex string) string

func registerRedirect() {
	storagemiddleware.Register(redirectName, func(_ context.Context, d driver.StorageDriver, opts map[string]any) (driver.StorageDriver, error) {
		f, ok := opts["redirect"].(RedirectFunc)
		if !ok || f == nil {
			return nil, errors.New("dnfrepo offload: redirect option missing")
		}
		return redirectDriver{d, f}, nil
	})
}

// redirectDriver lets a RedirectFunc answer blob downloads. Distribution asks only after its
// access check, and after finding the blob linked into the requested image.
type redirectDriver struct {
	driver.StorageDriver
	redirect RedirectFunc
}

var (
	blobDataRE = regexp.MustCompile(`^/docker/registry/v2/blobs/sha256/[0-9a-f]{2}/([0-9a-f]{64})/data$`)
	blobReqRE  = regexp.MustCompile(`^/v2/(.+)/blobs/sha256:[0-9a-f]{64}$`)
)

func (d redirectDriver) RedirectURL(r *http.Request, path string) (string, error) {
	blob, req := blobDataRE.FindStringSubmatch(path), blobReqRE.FindStringSubmatch(r.URL.Path)
	if blob == nil || req == nil {
		return "", nil
	}
	return d.redirect(r, req[1], blob[1]), nil
}

// ReadSeeker keeps the filesystem driver's fast path, which embedding the interface hides.
func (d redirectDriver) ReadSeeker(ctx context.Context, path string) (io.ReadSeekCloser, error) {
	return d.StorageDriver.(interface {
		ReadSeeker(context.Context, string) (io.ReadSeekCloser, error)
	}).ReadSeeker(ctx, path)
}

// BlobPath is the local file holding the blob with this sha256 hex.
func (r *Registry) BlobPath(sha string) string {
	return filepath.Join(r.root, "docker/registry/v2/blobs/sha256", sha[:2], sha, "data")
}

// Layers maps the sha256 hex of every layer of every tag of an image, on every platform, to
// its size. An image with nothing in storage has none.
func (r *Registry) Layers(ctx context.Context, image string) (map[string]int64, error) {
	out := map[string]int64{}
	names, err := r.TagNames(ctx, image)
	if errors.Is(err, ErrNoSuchRepo) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	rp, err := r.repository(ctx, image)
	if err != nil {
		return nil, err
	}
	ms, err := rp.Manifests(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[digest.Digest]bool{}
	var walk func(dg digest.Digest) error
	walk = func(dg digest.Digest) error {
		if seen[dg] {
			return nil
		}
		seen[dg] = true
		man, err := ms.Get(ctx, dg)
		if err != nil {
			return err
		}
		_, payload, err := man.Payload()
		if err != nil {
			return err
		}
		var m struct {
			Manifests []v1.Descriptor `json:"manifests"`
			Layers    []v1.Descriptor `json:"layers"`
		}
		if err := json.Unmarshal(payload, &m); err != nil {
			return err
		}
		for _, l := range m.Layers {
			if hex, ok := strings.CutPrefix(l.Digest.String(), "sha256:"); ok {
				out[hex] = l.Size
			}
		}
		for _, c := range m.Manifests {
			err := walk(c.Digest)
			var unknown distribution.ErrManifestUnknownRevision
			if err != nil && !errors.As(err, &unknown) { // an index may name platforms never pushed
				return err
			}
		}
		return nil
	}
	for _, n := range names {
		d, err := rp.Tags(ctx).Get(ctx, n)
		var gone distribution.ErrTagUnknown
		if errors.As(err, &gone) { // deleted since the listing
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := walk(d.Digest); err != nil {
			return nil, err
		}
	}
	return out, nil
}
