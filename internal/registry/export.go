package registry

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/distribution/distribution/v3"
	digest "github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// ExportArchive writes image name@dg as a docker-archive tar (the `docker save` layout), which
// scanners read without a daemon or registry credentials: `trivy image --input`, grype
// `docker-archive:`, Black Duck `--detect.docker.tar`. Layers keep their registry compression.
// ponytail: an image index exports only its first platform image.
func (r *Registry) ExportArchive(ctx context.Context, name, dg string, w io.Writer) error {
	d, err := digest.Parse(dg)
	if err != nil {
		return err
	}
	rp, err := r.repository(ctx, name)
	if err != nil {
		return err
	}
	ms, err := rp.Manifests(ctx)
	if err != nil {
		return err
	}
	payload, err := manifestPayload(ctx, ms, d)
	if err != nil {
		return err
	}
	var probe struct {
		Manifests []v1.Descriptor `json:"manifests"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil {
		return err
	}
	if len(probe.Manifests) > 0 {
		var child *v1.Descriptor
		for i, m := range probe.Manifests {
			if p := platform(m.Platform); p != "" && !strings.HasPrefix(p, "unknown/") {
				child = &probe.Manifests[i]
				break
			}
		}
		if child == nil {
			return fmt.Errorf("%s@%s: index has no platform image", name, dg)
		}
		if payload, err = manifestPayload(ctx, ms, child.Digest); err != nil {
			return err
		}
	}
	var m v1.Manifest
	if err := json.Unmarshal(payload, &m); err != nil {
		return err
	}
	entry := struct {
		Config   string
		RepoTags []string
		Layers   []string
	}{Config: m.Config.Digest.Encoded() + ".json", RepoTags: []string{name + ":scan"}}
	for _, l := range m.Layers {
		entry.Layers = append(entry.Layers, l.Digest.Encoded()+".tar")
	}
	mj, _ := json.Marshal([]any{entry})
	tw := tar.NewWriter(w)
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o644, Size: int64(len(mj))}); err != nil {
		return err
	}
	if _, err := tw.Write(mj); err != nil {
		return err
	}
	bs := rp.Blobs(ctx)
	add := func(file string, desc v1.Descriptor) error {
		rc, err := bs.Open(ctx, desc.Digest)
		if err != nil {
			return fmt.Errorf("blob %s: %w", desc.Digest, err)
		}
		defer rc.Close()
		if err := tw.WriteHeader(&tar.Header{Name: file, Mode: 0o644, Size: desc.Size}); err != nil {
			return err
		}
		_, err = io.CopyN(tw, rc, desc.Size)
		return err
	}
	if err := add(entry.Config, m.Config); err != nil {
		return err
	}
	for i, l := range m.Layers {
		if err := add(entry.Layers[i], l); err != nil {
			return err
		}
	}
	return tw.Close()
}

func manifestPayload(ctx context.Context, ms distribution.ManifestService, d digest.Digest) ([]byte, error) {
	man, err := ms.Get(ctx, d)
	if err != nil {
		return nil, err
	}
	_, p, err := man.Payload()
	return p, err
}
