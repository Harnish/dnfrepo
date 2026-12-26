package offload

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"dnfrepo/internal/config"
)

// TestLiveBucket runs against a real bucket when DNFREPO_TEST_S3=1 and the server's S3_*
// variables are set. It writes one 40 MiB object (multipart) under a test prefix and deletes it.
// DNFREPO_TEST_S3_INSECURE=1 accepts a self-signed certificate (local MinIO).
func TestLiveBucket(t *testing.T) {
	if os.Getenv("DNFREPO_TEST_S3") == "" {
		t.Skip("DNFREPO_TEST_S3 not set")
	}
	region := os.Getenv("S3_REGION")
	if region == "" {
		region = "auto"
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if os.Getenv("DNFREPO_TEST_S3_INSECURE") != "" {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	b, err := NewBucket(config.S3{Endpoint: os.Getenv("S3_ENDPOINT"), Bucket: os.Getenv("S3_BUCKET"), Region: region,
		AccessKeyID: os.Getenv("S3_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("S3_SECRET_ACCESS_KEY"), Prefix: "dnfrepo-live-test"}, tr)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := b.check(ctx); err != nil {
		t.Fatalf("check: %v", err)
	}
	data := make([]byte, 40<<20)
	rand.Read(data)
	h := sha256.Sum256(data)
	sha := hex.EncodeToString(h[:])
	defer b.remove(ctx, sha)
	if err := b.put(ctx, sha, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatalf("put: %v", err)
	}
	if l, err := b.list(ctx); err != nil || l[sha].size != int64(len(data)) {
		t.Fatalf("list: %v %v", l, err)
	}
	u, err := b.presign(ctx, sha, "hello-1.0~rc1+x.rpm")
	if err != nil {
		t.Fatal(err)
	}
	get := func(u, rng string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", u, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		resp, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			t.Fatal("download failed") // the error would contain the signed URL
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}
	resp, body := get(u, "")
	if resp.StatusCode != 200 || !bytes.Equal(body, data) || !strings.Contains(resp.Header.Get("Content-Disposition"), "hello-1.0~rc1+x.rpm") {
		t.Fatalf("download: %d, %d bytes, disposition %q", resp.StatusCode, len(body), resp.Header.Get("Content-Disposition"))
	}
	if resp, body := get(u, "bytes=41943030-"); resp.StatusCode != 206 || len(body) != 10 {
		t.Fatalf("range: %d, %d bytes", resp.StatusCode, len(body))
	}
	if resp, _ := get(strings.SplitN(u, "?", 2)[0], ""); resp.StatusCode < 400 {
		t.Errorf("the bucket is PUBLIC: an unsigned download answered %d", resp.StatusCode)
	}
	if err := b.remove(ctx, sha); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if l, err := b.list(ctx); err != nil || len(l) != 0 {
		t.Fatalf("after remove: %v %v", l, err)
	}
}
