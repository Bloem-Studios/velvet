package pluginsources_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/pluginsources"
)

func TestHTTPSFetcherRejectsOversizedResponsesAndUnsafeRedirects(t *testing.T) {
	for _, test := range []struct {
		name  string
		serve http.HandlerFunc
	}{
		{"oversized index", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(pluginsources.MaxIndexBytes+1))
			w.WriteHeader(200)
		}},
		{"insecure redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.com/index.json", 302)
		}},
		{"private redirect even in development", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://10.0.0.1/index.json", 302) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(test.serve)
			defer server.Close()
			fetcher := pluginsources.NewHTTPSFetcher(pluginsources.Config{AllowLoopbackHTTP: true})
			defer fetcher.Close()
			if _, err := fetcher.Fetch(context.Background(), server.URL+"/index.json", pluginsources.MaxIndexBytes); err == nil {
				t.Fatal("unsafe index accepted")
			}
		})
	}
}

func TestHTTPSFetcherRejectsOversizedPackage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(pluginsources.MaxPackageBytes+1))
		w.WriteHeader(200)
	}))
	defer server.Close()
	fetcher := pluginsources.NewHTTPSFetcher(pluginsources.Config{AllowLoopbackHTTP: true})
	defer fetcher.Close()
	if _, err := fetcher.Fetch(context.Background(), server.URL+"/package.vpkg", pluginsources.MaxPackageBytes); err == nil {
		t.Fatal("oversized package accepted")
	}
}

func TestHTTPSFetcherServesLoopbackHTTPOnlyWhenAllowed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "index") }))
	defer server.Close()
	denied := pluginsources.NewHTTPSFetcher(pluginsources.Config{})
	defer denied.Close()
	if _, err := denied.Fetch(context.Background(), server.URL+"/index.json", pluginsources.MaxIndexBytes); err == nil {
		t.Fatal("loopback HTTP fetched without permission")
	}
	allowed := pluginsources.NewHTTPSFetcher(pluginsources.Config{AllowLoopbackHTTP: true})
	defer allowed.Close()
	body, err := allowed.Fetch(context.Background(), server.URL+"/index.json", pluginsources.MaxIndexBytes)
	if err != nil || string(body) != "index" {
		t.Fatalf("permitted loopback fetch: %q %v", body, err)
	}
}

func TestVersionPrecedenceUsesSemverRatherThanLexicalOrder(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want int
	}{
		{"1.10.0", "1.9.0", 1}, {"1.0.0", "1.0.0-rc.1", 1}, {"1.0.0-alpha.2", "1.0.0-alpha.10", -1}, {"1.0.0+build.2", "1.0.0+build.1", 0},
	} {
		got, ok := pluginsources.CompareVersions(test.a, test.b)
		if !ok || got != test.want {
			t.Fatalf("%s versus %s: %d %v", test.a, test.b, got, ok)
		}
	}
	for _, version := range []string{"1.0", "01.0.0", "1.0.0-01", "latest"} {
		if _, ok := pluginsources.CompareVersions(version, "1.0.0"); ok {
			t.Fatalf("invalid version accepted: %s", version)
		}
	}
}
