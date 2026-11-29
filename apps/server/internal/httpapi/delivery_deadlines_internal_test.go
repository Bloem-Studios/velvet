package httpapi

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A delivery that outlasts the server-wide write timeout must still complete:
// a slow client drains a file far larger than socket buffers over several
// multiples of WriteTimeout.
func TestMediaDeliveryOutlivesServerWriteTimeout(t *testing.T) {
	root := t.TempDir()
	const size = 16 << 20
	if err := os.WriteFile(filepath.Join(root, "original.mp4"), bytes.Repeat([]byte{0x5a}, size), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	handler := NewTestHandler(t, Dependencies{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		handler.servePrivateRootFile(response, request, root, "original.mp4")
	}))
	server.Config.WriteTimeout = 250 * time.Millisecond
	server.Start()
	defer server.Close()

	response, err := http.Get(server.URL)
	if err != nil {
		t.Fatalf("request media: %v", err)
	}
	defer response.Body.Close()
	started := time.Now()
	buffer := make([]byte, 256<<10)
	var received int
	for {
		count, readErr := response.Body.Read(buffer)
		received += count
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			t.Fatalf("delivery was cut after %d of %d bytes in %s: %v", received, size, time.Since(started), readErr)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if received != size {
		t.Fatalf("received %d of %d bytes", received, size)
	}
	if elapsed := time.Since(started); elapsed < 2*server.Config.WriteTimeout {
		t.Fatalf("slow reader finished in %s; the test no longer exceeds the write timeout", elapsed)
	}
}

// Large administrator uploads get their own read window instead of the
// server-wide read timeout.
func TestLargeUploadOutlivesServerReadTimeout(t *testing.T) {
	received := make(chan int, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		extendLargeUploadDeadlines(response, request)
		payload, err := io.ReadAll(request.Body)
		if err != nil {
			received <- -1
			http.Error(response, err.Error(), http.StatusBadRequest)
			return
		}
		received <- len(payload)
		response.WriteHeader(http.StatusNoContent)
	}))
	server.Config.ReadTimeout = 250 * time.Millisecond
	server.Start()
	defer server.Close()

	reader, writer := io.Pipe()
	go func() {
		chunk := bytes.Repeat([]byte{0x7b}, 4096)
		for range 20 {
			if _, err := writer.Write(chunk); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = writer.Close()
	}()
	request, err := http.NewRequest(http.MethodPost, server.URL, reader)
	if err != nil {
		t.Fatalf("build upload: %v", err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("slow upload failed: %v", err)
	}
	_ = response.Body.Close()
	if got := <-received; response.StatusCode != http.StatusNoContent || got != 20*4096 {
		t.Fatalf("slow upload was cut: status=%d received=%d", response.StatusCode, got)
	}
}
