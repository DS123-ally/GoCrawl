package renderer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/parser"
)

func TestRenderJavaScriptPage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping headless browser test in short mode")
	}
	if _, err := findBrowser(""); err != nil {
		t.Skipf("no Chromium browser available: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><html><head><title>Initial</title></head><body><div id="app">Loading</div><script>
			document.title = "Rendered SPA";
			const app = document.getElementById("app");
			app.textContent = "Dynamic Content";
			const a = document.createElement("a");
			a.href = "/rendered-link";
			a.textContent = "Next";
			document.body.appendChild(a);
		</script></body></html>`))
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, err := New(ctx, Options{
		UserAgent: "GoCrawlTest/1.0",
		Timeout:   15 * time.Second,
		Wait:      100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	resp, err := r.Render(ctx, server.URL, nil)
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	if resp.Status != http.StatusOK {
		t.Fatalf("status=%d", resp.Status)
	}
	u, _ := url.Parse(server.URL)
	parsed, err := parser.ParseWithOptions(u, resp.ContentType, resp.Body, parser.Options{ExtractText: true})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Title != "Rendered SPA" {
		t.Fatalf("expected JS-updated title, got %q", parsed.Title)
	}
	if parsed.Text != "Dynamic Content Next" {
		t.Fatalf("expected JS-updated text, got %q", parsed.Text)
	}
	if len(parsed.Links) != 1 || parsed.Links[0] != server.URL+"/rendered-link" {
		t.Fatalf("expected JS-inserted link, got %v", parsed.Links)
	}
}
