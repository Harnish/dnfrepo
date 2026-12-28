// dnfrepo: web service managing signed dnf/yum repositories.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"dnfrepo/internal/access"
	"dnfrepo/internal/adminauth"
	"dnfrepo/internal/api"
	"dnfrepo/internal/config"
	"dnfrepo/internal/imagemirror"
	"dnfrepo/internal/mirror"
	"dnfrepo/internal/offload"
	"dnfrepo/internal/pipeline"
	"dnfrepo/internal/publish"
	"dnfrepo/internal/registry"
	"dnfrepo/internal/scan"
	"dnfrepo/internal/secretbox"
	"dnfrepo/internal/serve"
	"dnfrepo/internal/signer"
	"dnfrepo/internal/sources"
	"dnfrepo/internal/store"
	"dnfrepo/web"
)

// Stamped at build time with -ldflags -X (see Dockerfile).
var Version, Build = "dev", "unknown"

func main() {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	sg, err := signer.LoadOrCreate(filepath.Join(cfg.DataDir, "gpg", "signing-key.asc"))
	if err != nil {
		log.Fatal(err)
	}
	pub := publish.New(cfg.DataDir, sg)
	pub.Store = st
	rebuild := func(slug string) {
		if err := pub.Rebuild(context.Background(), slug); err != nil {
			log.Printf("rebuild %s: %v", slug, err)
		}
	}
	// repos without published metadata yet (new, or restored data dir)
	if repos, err := st.ListRepos(ctx); err == nil {
		for _, r := range repos {
			os.MkdirAll(pub.RepoDir(r.Slug), 0o755)
			published := "repodata"
			if r.Kind == store.KindDeb {
				published = "dists"
			}
			if _, err := os.Lstat(filepath.Join(pub.RepoDir(r.Slug), published)); err != nil {
				rebuild(r.Slug)
			}
		}
	}

	scanDir := filepath.Join(cfg.DataDir, "scan-staging") // image archives while they are scanned
	os.RemoveAll(scanDir)                                 // leftovers from a crash mid-scan
	os.MkdirAll(scanDir, 0o700)
	scanner := &scan.Service{Store: st, RepoDir: pub.RepoDir, TempDir: scanDir,
		Packages: scan.NewRunner(cfg.ScanCommand, cfg.ScanTimeout), Images: scan.NewRunner(cfg.ImageScanCommand, cfg.ScanTimeout)}
	var off *offload.Service // nil: every download is served locally
	if cfg.S3 != nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = 2 * time.Minute
		bucket, err := offload.NewBucket(*cfg.S3, tr)
		if err != nil {
			log.Fatalf("offload: %v", err)
		}
		off = &offload.Service{Store: st, Bucket: bucket, RepoDir: pub.RepoDir, Trusted: cfg.TrustedProxies, Local: cfg.S3.LocalCIDRs}
	}
	pl := &pipeline.Service{Store: st, Publisher: pub, MaxBytes: cfg.MaxUploadBytes, RebuildTimeout: cfg.RebuildTimeout, Dedup: cfg.Dedup, Scan: scanner, Stored: off.Kick}
	if repos, err := st.ListRepos(ctx); err == nil {
		for _, r := range repos {
			if moved, err := pl.QuarantineOrphans(ctx, r.Slug); err != nil {
				log.Printf("orphan sweep %s: %v", r.Slug, err)
			} else if len(moved) > 0 {
				log.Printf("orphan sweep %s: moved %v to %s/orphans/%s", r.Slug, moved, cfg.DataDir, r.Slug)
			}
		}
	}

	admin := adminauth.New(st, cfg, adminauth.LazyIDP(cfg)) // provider contacted on first login, not at boot
	sch := &sources.Scheduler{Store: st, Pipeline: pl, GitHubToken: cfg.GitHubToken}
	sch.Start(ctx)

	var box *secretbox.Box // nil without SECRET_KEY: mirrors then cannot store credentials
	if cfg.SecretKey != "" {
		if box, err = secretbox.New(cfg.SecretKey); err != nil {
			log.Fatal(err)
		}
	}
	// staging sits under DATA_DIR (same filesystem as the repos, so ingest can hardlink) but outside repos/
	// No overall client timeout: a sync is bounded by Syncer.Timeout (6h) via ctx. A stalled body
	// read is only bounded by that. ponytail: add a per-read idle deadline if stalls show up.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout, tr.TLSHandshakeTimeout = 60*time.Second, 15*time.Second
	syncer := &mirror.Syncer{Store: st, Pipeline: pl, Box: box, Client: &http.Client{Transport: tr},
		StagingDir: filepath.Join(cfg.DataDir, "mirror-staging"), MaxRPMBytes: cfg.MirrorMaxRPMBytes}
	syncer.Start(ctx)

	actor := func(r *http.Request) string { e, _ := admin.Authenticate(r); return e }
	var regAPI *api.RegistryAPI
	var v2 http.Handler
	if cfg.RegistryDir != "" {
		pol := &registry.Policy{Store: st, Trusted: cfg.TrustedProxies, Throttle: access.NewThrottle()}
		rc := registry.Config{Root: cfg.RegistryDir, Policy: pol}
		if off != nil {
			rc.Redirect = off.BlobURL
		}
		reg, err := registry.New(ctx, rc)
		if err != nil {
			log.Fatalf("registry: %v", err)
		}
		imgm := &imagemirror.Mirrors{Store: st, Reg: reg, Box: box, HTTP: &http.Client{Transport: tr},
			StagingDir: filepath.Join(cfg.DataDir, "image-staging")}
		imgm.Start(ctx, 0)
		scanner.Export = reg.ExportArchive
		reg.OnPush = func(name, dg string) {
			scanner.QueueImage(context.Background(), name, dg)
			off.Kick()
		}
		if off != nil {
			off.Images = reg
		}
		regAPI = &api.RegistryAPI{Store: st, Reg: reg, Policy: pol, Actor: actor, PublicHost: cfg.RegistryHost, Mirrors: imgm, Scan: scanner, Offload: off}
		v2 = reg.FrontHandler()
		log.Printf("container registry enabled (data %s)", cfg.RegistryDir)
	}
	off.Start(ctx)     // after Images is set
	scanner.Start(ctx) // after Export is set: the worker reads it
	log.Printf("security scanning: packages %v, images %v", scanner.PackagesEnabled(), scanner.ImagesEnabled())
	handler := api.Router(api.Deps{
		Registry:  regAPI,
		V2:        v2,
		Admin:     admin,
		Repos:     &api.Repos{Store: st, DataDir: cfg.DataDir, OnChange: rebuild, Offload: off, Destroy: syncer.Destroy},
		RepoUsers: &api.RepoUsers{Store: st},
		Packages:  &api.Packages{Pipeline: pl, Actor: actor},
		Sources:   &api.Sources{Store: st, Scheduler: sch},
		Mirrors:   &api.Mirrors{Store: st, Syncer: syncer, Box: box, Actor: actor, OnChange: rebuild},
		Serve: serve.Handler(serve.Deps{Store: st, RepoDir: pub.RepoDir, PublicKey: sg.PublicKeyArmored(),
			BaseURL: cfg.BaseURL, Trusted: cfg.TrustedProxies, Fetch: syncer.Fetch, Offload: off}),
		Static:  web.Dist(),
		Version: fmt.Sprintf("%s (build %s)", Version, Build),
		Ready:   api.StorageCheck(cfg.DataDir, 2*time.Second),
		Scans:   &api.Scans{Store: st, Scan: scanner},
		Offload: &api.Offload{Store: st, Svc: off},
	})

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		srv.Shutdown(sctx)
	}()
	log.Printf("dnfrepo %s (build %s) listening on %s", Version, Build, cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
