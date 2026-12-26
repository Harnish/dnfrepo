// Package s3test is a small in-memory S3 server for tests.
package s3test

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"dnfrepo/internal/config"
	"dnfrepo/internal/offload"
	"dnfrepo/internal/store"
)

type Object struct {
	Data     []byte
	Modified time.Time
}

// Fake serves one bucket named "bkt". Set Down to make every request fail.
type Fake struct {
	Srv *httptest.Server

	mu      sync.Mutex
	objects map[string]Object
	down    bool
	puts    int
}

func New(t testing.TB) *Fake {
	f := &Fake{objects: map[string]Object{}}
	f.Srv = httptest.NewTLSServer(f)
	t.Cleanup(f.Srv.Close)
	return f
}

func (f *Fake) Config() config.S3 {
	return config.S3{Endpoint: f.Srv.URL, Bucket: "bkt", AccessKeyID: "key", SecretAccessKey: "TOPSECRET", Region: "auto", Prefix: "p"}
}

func (f *Fake) SetDown(v bool) { f.mu.Lock(); f.down = v; f.mu.Unlock() }
func (f *Fake) Puts() int      { f.mu.Lock(); defer f.mu.Unlock(); return f.puts }

func (f *Fake) Set(key string, data []byte, mod time.Time) {
	f.mu.Lock()
	f.objects[key] = Object{data, mod}
	f.mu.Unlock()
}

func (f *Fake) Delete(key string) { f.mu.Lock(); delete(f.objects, key); f.mu.Unlock() }

func (f *Fake) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		http.Error(w, "down", http.StatusForbidden) // not retried by the client
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/bkt/")
	if !ok || key == "" {
		f.list(w, r)
		return
	}
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objects[key] = Object{b, time.Now()}
		f.puts++
		w.Header().Set("ETag", `"e"`)
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		o, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", `"e"`)
		w.Header().Set("Last-Modified", o.Modified.UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Length", fmt.Sprint(len(o.Data)))
		if r.Method == http.MethodGet {
			w.Write(o.Data)
		}
	}
}

func (f *Fake) list(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		Key, LastModified, ETag string
		Size                    int
	}
	var res struct {
		XMLName     xml.Name `xml:"ListBucketResult"`
		Name        string
		IsTruncated bool
		Contents    []entry
	}
	res.Name = "bkt"
	for k, o := range f.objects {
		if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
			res.Contents = append(res.Contents, entry{k, o.Modified.UTC().Format(time.RFC3339), `"e"`, len(o.Data)})
		}
	}
	w.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(w).Encode(res)
}

// Service returns a checked (healthy) offload service on this bucket that moves files of any size.
func (f *Fake) Service(t testing.TB, st *store.Store) *offload.Service {
	t.Helper()
	b, err := offload.NewBucket(f.Config(), f.Srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	s := &offload.Service{Store: st, Bucket: b, MinSize: 1}
	if !s.Check(context.Background()) {
		_, msg := s.Health()
		t.Fatalf("bucket check: %s", msg)
	}
	return s
}
