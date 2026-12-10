package iridiumtest

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/config"
)

// FakeS3 is an S3 bucket in memory, for tests of files on an S3 disk, such
// as laravelfiles.Disk("s3"): it answers the requests Laravel's S3 disk sends
// (put, copy, get with ranges, head, delete, list), and checks no signature.
type FakeS3 struct {
	bucket  string
	server  *httptest.Server
	mu      sync.Mutex
	objects map[string]*fakeObject
}

type fakeObject struct {
	body        []byte
	contentType string
	modified    time.Time
}

// NewFakeS3 starts a fake bucket named bucket, stopped when t ends.
func NewFakeS3(t testing.TB, bucket string) *FakeS3 {
	t.Helper()
	f := &FakeS3{bucket: bucket, objects: map[string]*fakeObject{}}
	f.server = httptest.NewServer(f)
	t.Cleanup(f.server.Close)
	return f
}

// URL is the bucket's endpoint.
func (f *FakeS3) URL() string { return f.server.URL }

// Disk is an S3 disk on the bucket.
func (f *FakeS3) Disk() config.S3Disk {
	return config.S3Disk{Bucket: f.bucket, Region: "us-east-1", Endpoint: f.server.URL, PathStyle: true,
		Credentials: config.AWSCredentials{AccessKeyID: "test", SecretAccessKey: "test"}}
}

// Env is the environment that gives a Laravel app an s3 disk on the bucket,
// for laraveltest.Env.
func (f *FakeS3) Env() map[string]string {
	return map[string]string{
		"AWS_BUCKET":                  f.bucket,
		"AWS_ENDPOINT":                f.server.URL,
		"AWS_USE_PATH_STYLE_ENDPOINT": "true",
		"AWS_DEFAULT_REGION":          "us-east-1",
		"AWS_ACCESS_KEY_ID":           "test",
		"AWS_SECRET_ACCESS_KEY":       "test",
	}
}

// Has reports whether the bucket holds key.
func (f *FakeS3) Has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.objects[key]
	return ok
}

// Age backdates every object whose key starts with prefix.
func (f *FakeS3) Age(prefix string, by time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, object := range f.objects {
		if strings.HasPrefix(key, prefix) {
			object.modified = object.modified.Add(-by)
		}
	}
}

func (f *FakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != f.bucket {
		s3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && key == "":
		f.list(w, r.URL.Query())
	case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
		source, _ := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
		object, ok := f.objects[strings.TrimPrefix(source, "/"+f.bucket+"/")]
		if !ok {
			s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		copied := *object
		copied.modified = time.Now()
		f.objects[key] = &copied
		_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"copied"</ETag></CopyObjectResult>`)
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.objects[key] = &fakeObject{body: body, contentType: r.Header.Get("Content-Type"), modified: time.Now()}
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		object, ok := f.objects[key]
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("ETag", `"`+object.modified.Format(time.RFC3339Nano)+`"`)
		if object.contentType != "" {
			w.Header().Set("Content-Type", object.contentType)
		}
		http.ServeContent(w, r, key, object.modified, bytes.NewReader(object.body))
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		s3Error(w, http.StatusNotImplemented, "NotImplemented")
	}
}

// list answers ListObjectsV2, in one page.
func (f *FakeS3) list(w http.ResponseWriter, query url.Values) {
	type content struct{ Key string }
	type common struct{ Prefix string }
	var result struct {
		XMLName        xml.Name  `xml:"ListBucketResult"`
		Contents       []content `xml:"Contents"`
		CommonPrefixes []common  `xml:"CommonPrefixes"`
		IsTruncated    bool
	}
	prefix, delimiter := query.Get("prefix"), query.Get("delimiter")
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	seen := map[string]bool{}
	for _, key := range keys {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		if dir, _, nested := strings.Cut(rest, "/"); delimiter == "/" && nested {
			if !seen[dir] {
				seen[dir] = true
				result.CommonPrefixes = append(result.CommonPrefixes, common{Prefix: prefix + dir + "/"})
			}
			continue
		}
		result.Contents = append(result.Contents, content{Key: key})
	}
	_ = xml.NewEncoder(w).Encode(result)
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<Error><Code>"+code+"</Code></Error>")
}
