// Package parser extracts page metadata and links from static HTML.
package parser

import (
	"bytes"
	"fmt"
	"mime"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// Page contains the metadata extracted from a response body.
type Page struct {
	Title string
	Text  string
	Links []string
}

// Options configures optional HTML extraction behavior.
type Options struct {
	ExtractText bool
}

// Parse reads HTML only. Non-HTML responses produce an empty Page without error.
// Link scope is evaluated separately by the crawler's scheduler.
func Parse(pageURL *url.URL, contentType string, body []byte) (Page, error) {
	return ParseWithOptions(pageURL, contentType, body, Options{})
}

// ParseWithOptions reads HTML and extracts metadata, links, and optionally visible text.
func ParseWithOptions(pageURL *url.URL, contentType string, body []byte, opts Options) (Page, error) {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || (mediaType != "text/html" && mediaType != "application/xhtml+xml") {
		return Page{}, nil
	}
	if !validHTTPURL(pageURL) {
		return Page{}, fmt.Errorf("invalid page URL")
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return Page{}, fmt.Errorf("parse HTML: %w", err)
	}
	page := Page{Title: strings.TrimSpace(doc.Find("title").First().Text())}
	base := pageURL
	if href, ok := doc.Find("base[href]").First().Attr("href"); ok {
		if resolved := resolve(pageURL, href); resolved != nil {
			base = resolved
		}
	}
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		if resolved := resolve(base, href); resolved != nil {
			page.Links = append(page.Links, Normalize(resolved))
		}
	})
	if opts.ExtractText {
		doc.Find("script, style, noscript, template, svg").Remove()
		root := doc.Find("body")
		if root.Length() == 0 {
			root = doc.Selection
		}
		page.Text = extractVisibleText(root)
	}
	return page, nil
}

func extractVisibleText(s *goquery.Selection) string {
	var parts []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			if t := strings.TrimSpace(n.Data); t != "" {
				parts = append(parts, strings.Fields(t)...)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for _, n := range s.Nodes {
		walk(n)
	}
	return strings.Join(parts, " ")
}

func resolve(base *url.URL, href string) *url.URL {
	href = strings.TrimSpace(href)
	if href == "" {
		return nil
	}
	ref, err := url.Parse(href)
	if err != nil {
		return nil
	}
	resolved := base.ResolveReference(ref)
	if !validHTTPURL(resolved) {
		return nil
	}
	return resolved
}

func validHTTPURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// NormalizeHost lowercases the host and removes the scheme's default port.
// Non-default ports and IPv6 brackets are preserved.
func NormalizeHost(u *url.URL) string {
	host := strings.ToLower(u.Host)
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		return strings.TrimSuffix(host, ":"+port)
	}
	return host
}

// Normalize removes fragments and normalizes the host, default port and empty path, while
// preserving the query string and escaped path. It does not mutate the URL.
func Normalize(u *url.URL) string {
	normalized := *u
	normalized.Fragment = ""
	normalized.RawFragment = ""
	normalized.Host = NormalizeHost(u)
	if normalized.Path == "" {
		normalized.Path = "/"
	}
	return normalized.String()
}
