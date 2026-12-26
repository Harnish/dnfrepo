// Package offload copies package files and image layers to an S3-compatible bucket and hands
// out presigned URLs for them, so downloads do not use this server's own connection. Local
// disk stays the source of truth; the bucket can be emptied or switched off at any time.
package offload

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"dnfrepo/internal/config"
)

const urlTTL = 15 * time.Minute

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Bucket is one bucket (and key prefix) used only by this dnfrepo.
type Bucket struct {
	c            *minio.Client
	name, prefix string
}

// NewBucket connects lazily: nothing is sent until the first call. tr may be nil.
func NewBucket(cfg config.S3, tr http.RoundTripper) (*Bucket, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	c, err := minio.New(u.Host, &minio.Options{Secure: true, Region: cfg.Region, Transport: tr, BucketLookup: minio.BucketLookupPath,
		Creds: credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, "")})
	if err != nil {
		return nil, err
	}
	p := strings.Trim(cfg.Prefix, "/")
	if p != "" {
		p += "/"
	}
	return &Bucket{c: c, name: cfg.Bucket, prefix: p}, nil
}

func (b *Bucket) key(sha string) string { return b.prefix + "sha256/" + sha[:2] + "/" + sha }

// shaOf is the inverse of key; "" for any key this package would not have written.
func (b *Bucket) shaOf(key string) string {
	if sha := key[strings.LastIndex(key, "/")+1:]; shaRe.MatchString(sha) && b.key(sha) == key {
		return sha
	}
	return ""
}

// check proves the bucket answers and the credentials work.
func (b *Bucket) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for o := range b.c.ListObjects(ctx, b.name, minio.ListObjectsOptions{Prefix: b.prefix, MaxKeys: 1}) {
		return o.Err // the first entry is enough; cancel stops the listing
	}
	return ctx.Err()
}

func (b *Bucket) put(ctx context.Context, sha string, r io.Reader, size int64) error {
	// SendContentMd5: checksums every S3-compatible service accepts, instead of CRC32C headers.
	_, err := b.c.PutObject(ctx, b.name, b.key(sha), r, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream", SendContentMd5: true, NumThreads: 2})
	if err != nil {
		return err
	}
	st, err := b.c.StatObject(ctx, b.name, b.key(sha), minio.StatObjectOptions{})
	if err == nil && st.Size != size {
		err = fmt.Errorf("bucket stored %d bytes, want %d", st.Size, size)
	}
	return err
}

func (b *Bucket) remove(ctx context.Context, sha string) error {
	return b.c.RemoveObject(ctx, b.name, b.key(sha), minio.RemoveObjectOptions{})
}

type object struct {
	size     int64
	modified time.Time
}

// list returns every object written by this package, by sha256.
func (b *Bucket) list(ctx context.Context) (map[string]object, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := map[string]object{}
	for o := range b.c.ListObjects(ctx, b.name, minio.ListObjectsOptions{Prefix: b.prefix + "sha256/", Recursive: true}) {
		if o.Err != nil {
			return nil, o.Err
		}
		if sha := b.shaOf(o.Key); sha != "" {
			out[sha] = object{o.Size, o.LastModified}
		}
	}
	return out, ctx.Err()
}

// presign returns a GET URL valid for urlTTL. It does not contact the bucket.
func (b *Bucket) presign(ctx context.Context, sha, filename string) (string, error) {
	q := url.Values{}
	if filename != "" {
		q.Set("response-content-disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	}
	u, err := b.c.PresignedGetObject(ctx, b.name, b.key(sha), urlTTL, q)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}
