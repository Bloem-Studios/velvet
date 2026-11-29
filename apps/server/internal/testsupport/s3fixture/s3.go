// Package s3fixture provides an in-process S3 HTTP boundary for integration tests.
// It does not simulate Velvet storage or its repository.
package s3fixture

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type object struct {
	data         []byte
	digest, etag string
}
type Server struct {
	URL     string
	mu      sync.Mutex
	objects map[string]object
	puts    int
	status  int
}

func New(t *testing.T) *Server {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	s := &Server{objects: map[string]object{}}
	server := httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = server.URL
	t.Cleanup(server.Close)
	return s
}

func (s *Server) Fail(status int) { s.mu.Lock(); defer s.mu.Unlock(); s.status = status }
func (s *Server) Puts() int       { s.mu.Lock(); defer s.mu.Unlock(); return s.puts }
func (s *Server) Count() int      { s.mu.Lock(); defer s.mu.Unlock(); return len(s.objects) }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	if !strings.Contains(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	key := r.URL.Path
	if r.Method == http.MethodHead && strings.Count(strings.Trim(key, "/"), "/") == 0 {
		return // HeadBucket: the fixture bucket exists unless Fail is set.
	}
	if r.Method == http.MethodPut {
		if _, exists := s.objects[key]; exists && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(412)
			_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		hash := sha256.Sum256(data)
		if r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(hash[:]) {
			w.WriteHeader(400)
			return
		}
		etag := `"` + hex.EncodeToString(hash[:]) + `"`
		s.objects[key] = object{data: data, digest: r.Header.Get("X-Amz-Meta-Sha256"), etag: etag}
		s.puts++
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(hash[:]))
		return
	}
	if r.Method == http.MethodDelete {
		// DeleteObject succeeds whether or not the key exists.
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	o, ok := s.objects[key]
	if !ok {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
		return
	}
	w.Header().Set("ETag", o.etag)
	w.Header().Set("X-Amz-Meta-Sha256", o.digest)
	w.Header().Set("Last-Modified", "Sun, 20 Sep 2026 00:00:00 GMT")
	w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
	if r.Method == http.MethodHead {
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	if match := r.Header.Get("If-Match"); match != "" && match != o.etag {
		w.WriteHeader(412)
		return
	}
	data := o.data
	if value := r.Header.Get("Range"); value != "" {
		var start int
		if _, err := fmt.Sscanf(value, "bytes=%d-", &start); err != nil || start < 0 || start >= len(data) {
			w.WriteHeader(416)
			return
		}
		data = data[start:]
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(o.data)-1, len(o.data)))
		w.WriteHeader(206)
	}
	_, _ = w.Write(data)
}
