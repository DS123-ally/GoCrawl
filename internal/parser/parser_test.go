 package parser

import (
	"net/url"
	"reflect"
	"testing"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestParseHTML(t *testing.T) {
	base := mustURL(t, "https://EXAMPLE.com/docs/start?old=1")
	body := []byte(`<title> GoCrawl &amp; Go </title>
	<a href="next?lang=go&amp;page=2#section">Next</a>
	<a href="../about">About</a>
	<a href="/root#top">Root</a>
	<a href="//Other.EXAMPLE/path?q=a%20b#part">External</a>
	<a href="#local">Local</a>
	<a href="mailto:hello@example.com">Email</a>
	<a href="tel:123">Phone</a>
	<a href="javascript:alert(1)">Script</a>
	<a href="https://user:password@example.com">Credentials</a>
	<a href="https://">No host</a>
	<a href="/%zz">Invalid</a>
	<a href=" ">Empty</a><a>No href</a>`)
	page, err := Parse(base, "text/html; charset=utf-8", body)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "GoCrawl & Go" {
		t.Fatalf("unexpected title %q", page.Title)
	}
	want := []string{
		"https://example.com/docs/next?lang=go&page=2",
		"https://example.com/about",
		"https://example.com/root",
		"https://other.example/path?q=a%20b",
		"https://example.com/docs/start?old=1",
	}
	if !reflect.DeepEqual(page.Links, want) {
		t.Fatalf("links = %v, want %v", page.Links, want)
	}
}

func TestParseHTMLBase(t *testing.T) {
	base := mustURL(t, "https://example.com/docs/page")
	page, err := Parse(base, "application/xhtml+xml", []byte(`<base href="/assets/"><base href="/ignored/"><a href="one">Link</a>`))
	if err != nil || !reflect.DeepEqual(page.Links, []string{"https://example.com/assets/one"}) {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
}

func TestParseSkipsNonHTML(t *testing.T) {
	base := mustURL(t, "https://example.com/file")
	for _, contentType := range []string{"application/pdf", "image/png", "application/json", "text/plain", "", "application/text/html"} {
		t.Run(contentType, func(t *testing.T) {
			page, err := Parse(base, contentType, []byte(`<title>Ignore</title><a href="/secret">Link</a>`))
			if err != nil || page.Title != "" || len(page.Links) != 0 {
				t.Fatalf("page = %+v, err = %v", page, err)
			}
		})
	}
}

func TestNormalizeDefaultPorts(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"http://EXAMPLE.com:80#top", "http://example.com/"},
		{"https://EXAMPLE.com:443/page?q=1#part", "https://example.com/page?q=1"},
		{"https://example.com:8443/a%2Fb?q=2", "https://example.com:8443/a%2Fb?q=2"},
		{"http://example.com:443/", "http://example.com:443/"},
		{"http://[::1]:80/", "http://[::1]/"},
		{"https://[::1]:8443/", "https://[::1]:8443/"},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			u := mustURL(t, tt.raw)
			if got := Normalize(u); got != tt.want {
				t.Fatalf("Normalize(%q) = %q, want %q", tt.raw, got, tt.want)
			}
			if got := u.String(); got != tt.raw {
				t.Fatalf("Normalize mutated URL: %q", got)
			}
		})
	}
}

func TestParseWithOptionsExtractText(t *testing.T) {
	u := mustURL(t, "https://example.com/page")
	body := []byte(`<html><head><title>Title</title><style>.x{color:red}</style></head><body><script>console.log("ignore")</script><h1>Hello</h1><p>World   from <a href="/next">GoCrawl</a></p><noscript>nojs</noscript></body></html>`)
	page, err := ParseWithOptions(u, "text/html; charset=utf-8", body, Options{ExtractText: true})
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "Title" {
		t.Fatalf("title=%q", page.Title)
	}
	if page.Text != "Hello World from GoCrawl" {
		t.Fatalf("text=%q", page.Text)
	}
	if len(page.Links) != 1 || page.Links[0] != "https://example.com/next" {
		t.Fatalf("links=%v", page.Links)
	}
}
