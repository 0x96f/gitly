package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeS3 is a minimal path-style S3 server for one bucket.
type fakeS3 struct {
	mu       sync.Mutex
	bucket   string
	objects  map[string][]byte
	types    map[string]string
	requests int
	authSeen []string
	srv      *httptest.Server
}

func newFakeS3(t *testing.T, bucket string) *fakeS3 {
	t.Helper()
	f := &fakeS3{bucket: bucket, objects: map[string][]byte{}, types: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeS3) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func s3Err(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

func (f *fakeS3) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))

	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != f.bucket {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s3Err(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	if key == "" {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		f.list(w, r)
		return
	}
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objects[key] = b
		f.types[key] = r.Header.Get("Content-Type")
		w.Header().Set("ETag", `"x"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		b, ok := f.objects[key]
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			s3Err(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		s3Err(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

type listResult struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	Name                  string
	Prefix                string
	KeyCount              int
	MaxKeys               int
	IsTruncated           bool
	NextContinuationToken string `xml:",omitempty"`
	Contents              []struct {
		Key string
	}
}

func (f *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	max := 1000
	if v := q.Get("max-keys"); v != "" {
		max, _ = strconv.Atoi(v)
	}
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	start := q.Get("continuation-token") // token is the last key returned
	if start != "" {
		i := sort.SearchStrings(keys, start)
		if i < len(keys) && keys[i] == start {
			i++
		}
		keys = keys[i:]
	}
	res := listResult{Name: f.bucket, Prefix: prefix, MaxKeys: max}
	if len(keys) > max {
		keys = keys[:max]
		res.IsTruncated = true
		res.NextContinuationToken = keys[len(keys)-1]
	}
	for _, k := range keys {
		res.Contents = append(res.Contents, struct{ Key string }{k})
	}
	res.KeyCount = len(keys)
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(res)
}

func (f *fakeS3) cfg(base string) S3Config {
	return S3Config{Endpoint: f.srv.URL, Region: "us-east-1", Bucket: f.bucket,
		AccessKey: "AKIATEST", SecretKey: "super-secret-value", BasePath: base}
}

func TestNewS3ConfigValidation(t *testing.T) {
	good := S3Config{Endpoint: "http://localhost:1", Region: "r", Bucket: "b", AccessKey: "a", SecretKey: "super-secret-value"}
	mut := func(fn func(*S3Config)) S3Config { c := good; fn(&c); return c }
	tests := []struct {
		name string
		cfg  S3Config
	}{
		{"empty endpoint", mut(func(c *S3Config) { c.Endpoint = "" })},
		{"relative endpoint", mut(func(c *S3Config) { c.Endpoint = "localhost:8333" })},
		{"bad scheme", mut(func(c *S3Config) { c.Endpoint = "ftp://x" })},
		{"no host", mut(func(c *S3Config) { c.Endpoint = "http://" })},
		{"no bucket", mut(func(c *S3Config) { c.Bucket = "" })},
		{"no region", mut(func(c *S3Config) { c.Region = "" })},
		{"no access key", mut(func(c *S3Config) { c.AccessKey = "" })},
		{"no secret key", mut(func(c *S3Config) { c.SecretKey = "" })},
		{"dotdot base", mut(func(c *S3Config) { c.BasePath = "a/../b" })},
		{"dot base", mut(func(c *S3Config) { c.BasePath = "./a" })},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewS3(context.Background(), tt.cfg)
			if err == nil {
				t.Fatal("want error")
			}
			if strings.Contains(err.Error(), "super-secret-value") {
				t.Fatalf("error leaks secret: %v", err)
			}
		})
	}
}

func TestNormalizeBasePath(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "a": "a/", "/a/b": "a/b/", "a/b/": "a/b/", "//a": "a/"} {
		got, err := normalizeBasePath(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v want %q", in, got, err, want)
		}
	}
}

func TestNewS3MissingBucket(t *testing.T) {
	f := newFakeS3(t, "real")
	cfg := f.cfg("")
	cfg.Bucket = "missing"
	_, err := NewS3(context.Background(), cfg)
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), f.srv.URL) {
		t.Fatalf("error should name bucket and endpoint: %v", err)
	}
	if strings.Contains(err.Error(), cfg.SecretKey) {
		t.Fatal("error leaks secret")
	}
}

func TestS3RoundTrip(t *testing.T) {
	f := newFakeS3(t, "bkt")
	ctx := context.Background()
	s, err := NewS3(ctx, f.cfg("/attachments"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "k1", []byte("hello"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	body, ok := f.objects["attachments/k1"]
	ct := f.types["attachments/k1"]
	f.mu.Unlock()
	if !ok || string(body) != "hello" || ct != "text/plain" {
		t.Fatalf("stored wrong: ok=%v body=%q ct=%q", ok, body, ct)
	}
	if got := readAll(t, s, "k1"); got != "hello" {
		t.Fatalf("got %q", got)
	}
	if err := s.Put(ctx, "k1", []byte("bye"), ""); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, s, "k1"); got != "bye" {
		t.Fatalf("got %q", got)
	}
	if err := s.Delete(ctx, "k1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "k1"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if _, err := s.Open(ctx, "k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	for i, a := range f.authSeen {
		if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 ") || !strings.Contains(a, "Credential=AKIATEST/") {
			t.Fatalf("request %d lacks SigV4 auth: %q", i, a)
		}
	}
}

func TestS3ListPagination(t *testing.T) {
	f := newFakeS3(t, "bkt")
	ctx := context.Background()
	s, err := NewS3(ctx, f.cfg("base"))
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	for i := 0; i < 2500; i++ {
		f.objects[fmt.Sprintf("base/key-%05d", i)] = nil
	}
	f.objects["base/nested/deep"] = nil
	f.objects["base/.hidden"] = nil
	f.objects["other/outside"] = nil
	f.objects["basement"] = nil
	f.mu.Unlock()

	seen := map[string]bool{}
	if err := s.List(ctx, func(k string) error { seen[k] = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2500 {
		t.Fatalf("got %d keys", len(seen))
	}
	for _, bad := range []string{"nested/deep", "deep", ".hidden", "outside", "base/key-00000"} {
		if seen[bad] {
			t.Errorf("unexpected key %q", bad)
		}
	}
	if !seen["key-00000"] || !seen["key-02499"] {
		t.Error("missing expected keys")
	}

	stop := errors.New("stop")
	n := 0
	if err := s.List(ctx, func(string) error { n++; return stop }); !errors.Is(err, stop) || n != 1 {
		t.Fatalf("want stop after 1, got err=%v n=%d", err, n)
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.List(cctx, func(string) error { return nil }); err == nil {
		t.Fatal("want error on cancelled ctx")
	}
}

func TestS3HostileKeysMakeNoRequests(t *testing.T) {
	f := newFakeS3(t, "bkt")
	ctx := context.Background()
	s, err := NewS3(ctx, f.cfg("base"))
	if err != nil {
		t.Fatal(err)
	}
	before := f.count()
	for _, k := range []string{"", ".", "..", "../x", "/etc/passwd", "a/b", `a\b`, ".hidden", "a\x00b", "\xff", strings.Repeat("a", 129)} {
		if err := s.Put(ctx, k, []byte("x"), ""); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("put %q: %v", k, err)
		}
		if _, err := s.Open(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("open %q: %v", k, err)
		}
		if err := s.Delete(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("delete %q: %v", k, err)
		}
	}
	if got := f.count(); got != before {
		t.Fatalf("hostile keys caused %d requests", got-before)
	}
}

func TestS3Integration(t *testing.T) {
	env := func(n string) string { return os.Getenv("GITLY_TEST_S3_" + n) }
	if env("ENDPOINT") == "" || env("BUCKET") == "" || env("ACCESS_KEY") == "" || env("SECRET_KEY") == "" {
		t.Skip("set GITLY_TEST_S3_ENDPOINT, _BUCKET, _ACCESS_KEY and _SECRET_KEY to run")
	}
	region := env("REGION")
	if region == "" {
		region = "us-east-1"
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	ctx := context.Background()
	s, err := NewS3(ctx, S3Config{Endpoint: env("ENDPOINT"), Region: region, Bucket: env("BUCKET"),
		AccessKey: env("ACCESS_KEY"), SecretKey: env("SECRET_KEY"), BasePath: "gitly-test-" + hex.EncodeToString(rnd[:])})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Delete(ctx, "itest") })
	if err := s.Put(ctx, "itest", []byte("payload"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, s, "itest"); got != "payload" {
		t.Fatalf("got %q", got)
	}
	var keys []string
	if err := s.List(ctx, func(k string) error { keys = append(keys, k); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != "itest" {
		t.Fatalf("list: %v", keys)
	}
	if err := s.Delete(ctx, "itest"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, "itest"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}
