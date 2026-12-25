package sitemap

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/fetcher"
)

func TestDiscoverFromRobotsAndSitemapIndex(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/index.xml\n", base)
	})
	mux.HandleFunc("/index.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <sitemap><loc>%s/pages.xml</loc></sitemap>
  <sitemap><loc>%s/more.xml.gz</loc></sitemap>
</sitemapindex>`, base, base)
	})
	mux.HandleFunc("/pages.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>%s/a</loc></url>
  <url><loc>%s/b</loc></url>
</urlset>`, base, base)
	})
	mux.HandleFunc("/more.xml.gz", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = fmt.Fprintf(gz, `<urlset><url><loc>%s/c</loc></url></urlset>`, base)
		_ = gz.Close()
		w.Header().Set("Content-Type", "application/x-gzip")
		_, _ = w.Write(buf.Bytes())
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	base = server.URL

	client := fetcher.New(5*time.Second, "GoCrawlTest")
	got, err := Discover(context.Background(), client, server.URL, 10)
	if err != nil {
		t.Fatalf("Discover error: %v", err)
	}
	want := []string{base + "/a", base + "/b", base + "/c"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestDiscoverFallbackAndMissing(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<urlset><url><loc>%s/one</loc></url><url><loc>%s/two</loc></url></urlset>`, base, base)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	base = server.URL

	client := fetcher.New(5*time.Second, "GoCrawlTest")
	got, err := Discover(context.Background(), client, server.URL, 1)
	if err != nil {
		t.Fatalf("Discover error: %v", err)
	}
	if len(got) != 1 || got[0] != base+"/one" {
		t.Fatalf("expected capped fallback [one], got %v", got)
	}

	emptyServer := httptest.NewServer(http.NotFoundHandler())
	defer emptyServer.Close()
	got, err = Discover(context.Background(), client, emptyServer.URL, 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty result for 404 sitemap, got %v err=%v", got, err)
	}
}
