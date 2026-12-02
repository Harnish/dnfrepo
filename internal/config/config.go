// Package config loads service settings from environment variables.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr, DataDir, DatabaseURL, BaseURL string
	TrustedProxies                            []netip.Prefix
	OIDCIssuer, OIDCClientID                  string
	OIDCClientSecret, OIDCAdminGroup          string
	GitHubToken                               string
	AdminEmail, AdminPassword                 string // optional local admin login (homelab); replaces OIDC when set
	MaxUploadBytes                            int64
	MirrorMaxRPMBytes                         int64         // per mirrored rpm
	SecretKey                                 string        // optional; seals upstream credentials
	RebuildTimeout                            time.Duration // metadata rebuild timeout
	Dedup                                     bool          // hardlink identical rpms on ingest
	RegistryDir                               string        // REGISTRY_DIR: container registry data dir; empty disables the registry
	RegistryHost                              string        // host in pull commands (REGISTRY_HOST; default: host of BASE_URL)
	ScanCommand                               string        // SCAN_COMMAND: scanner run on each package file ({file}); empty disables
	ImageScanCommand                          string        // IMAGE_SCAN_COMMAND: scanner run on a docker-archive tar of each image ({file})
	ScanTimeout                               time.Duration // SCAN_TIMEOUT: per scan, default 10m
}

func Load(getenv func(string) string) (Config, error) {
	def := func(k, d string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return d
	}
	c := Config{
		ListenAddr:        def("LISTEN_ADDR", ":8080"),
		DataDir:           def("DATA_DIR", "/data"),
		DatabaseURL:       getenv("DATABASE_URL"),
		BaseURL:           strings.TrimRight(getenv("BASE_URL"), "/"),
		OIDCIssuer:        getenv("OIDC_ISSUER"),
		OIDCClientID:      getenv("OIDC_CLIENT_ID"),
		OIDCClientSecret:  getenv("OIDC_CLIENT_SECRET"),
		OIDCAdminGroup:    def("OIDC_ADMIN_GROUP", "dnfrepo-admins"),
		GitHubToken:       getenv("GITHUB_TOKEN"),
		AdminEmail:        strings.ToLower(strings.TrimSpace(getenv("ADMIN_EMAIL"))),
		AdminPassword:     getenv("ADMIN_PASSWORD"),
		MaxUploadBytes:    1 << 30,
		MirrorMaxRPMBytes: 4 << 30,
		SecretKey:         getenv("SECRET_KEY"),
		RebuildTimeout:    10 * time.Minute,
		ScanCommand:       strings.TrimSpace(getenv("SCAN_COMMAND")),
		ImageScanCommand:  strings.TrimSpace(getenv("IMAGE_SCAN_COMMAND")),
		ScanTimeout:       10 * time.Minute,
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL required")
	}
	if c.BaseURL == "" {
		return c, fmt.Errorf("BASE_URL required")
	}
	if (c.AdminEmail == "") != (c.AdminPassword == "") {
		return c, fmt.Errorf("ADMIN_EMAIL and ADMIN_PASSWORD must be set together")
	}
	for k, v := range map[string]string{"OIDC_ISSUER": c.OIDCIssuer, "OIDC_CLIENT_ID": c.OIDCClientID, "OIDC_CLIENT_SECRET": c.OIDCClientSecret} {
		if v == "" && c.AdminEmail == "" { // local admin login replaces OIDC
			return c, fmt.Errorf("%s required", k)
		}
	}
	if v := getenv("MAX_UPLOAD_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return c, fmt.Errorf("MAX_UPLOAD_BYTES: %w", err)
		}
		c.MaxUploadBytes = n
	}
	if v := getenv("MIRROR_MAX_RPM_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return c, fmt.Errorf("MIRROR_MAX_RPM_BYTES: %w", err)
		}
		c.MirrorMaxRPMBytes = n
	}
	if v := getenv("REBUILD_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, fmt.Errorf("REBUILD_TIMEOUT: %w", err)
		}
		c.RebuildTimeout = d
	}
	if v := getenv("DEDUP"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("DEDUP: %w", err)
		}
		c.Dedup = b
	}
	for k, v := range map[string]string{"SCAN_COMMAND": c.ScanCommand, "IMAGE_SCAN_COMMAND": c.ImageScanCommand} {
		if v != "" && !strings.Contains(v, "{file}") {
			return c, fmt.Errorf("%s must contain {file}, where the file to scan goes", k)
		}
	}
	if v := getenv("SCAN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return c, fmt.Errorf("SCAN_TIMEOUT: invalid duration %q", v)
		}
		c.ScanTimeout = d
	}
	c.RegistryDir = getenv("REGISTRY_DIR")
	c.RegistryHost = getenv("REGISTRY_HOST")
	if c.RegistryHost == "" {
		if u, err := url.Parse(c.BaseURL); err == nil {
			c.RegistryHost = u.Host
		}
	}
	for _, p := range strings.Split(getenv("TRUSTED_PROXIES"), ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		pf, err := netip.ParsePrefix(p)
		if err != nil {
			a, err2 := netip.ParseAddr(p)
			if err2 != nil {
				return c, fmt.Errorf("TRUSTED_PROXIES %q: %w", p, err)
			}
			pf = netip.PrefixFrom(a, a.BitLen())
		}
		c.TrustedProxies = append(c.TrustedProxies, pf)
	}
	return c, nil
}
