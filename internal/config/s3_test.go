package config

import (
	"strings"
	"testing"
)

func TestLoadS3(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "x", "BASE_URL": "https://r", "ADMIN_EMAIL": "a@x", "ADMIN_PASSWORD": "p"}
	full := map[string]string{"S3_ENDPOINT": "https://acct.r2.cloudflarestorage.com", "S3_BUCKET": "b", "S3_ACCESS_KEY_ID": "k", "S3_SECRET_ACCESS_KEY": "TOPSECRET"}
	load := func(over map[string]string, s3 bool) (Config, error) {
		return Load(func(k string) string {
			if v, ok := over[k]; ok {
				return v
			}
			if v, ok := full[k]; ok && s3 {
				return v
			}
			return base[k]
		})
	}
	if c, err := load(nil, false); err != nil || c.S3 != nil {
		t.Fatalf("unset: %+v %v", c.S3, err)
	}
	c, err := load(map[string]string{"S3_LOCAL_CIDRS": "192.168.0.0/16, 10.1.1.1"}, true)
	if err != nil || c.S3 == nil || c.S3.Region != "auto" || len(c.S3.LocalCIDRs) != 2 {
		t.Fatalf("full: %+v %v", c.S3, err)
	}
	for name, over := range map[string]map[string]string{
		"partial":  {"S3_BUCKET": ""},
		"http":     {"S3_ENDPOINT": "http://acct.example"},
		"path":     {"S3_ENDPOINT": "https://acct.example/bucket"},
		"bad cidr": {"S3_LOCAL_CIDRS": "nope"},
	} {
		if _, err := load(over, true); err == nil || strings.Contains(err.Error(), "TOPSECRET") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
