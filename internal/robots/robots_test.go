package robots

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/fetcher"
)

func TestRulesStatus(t *testing.T) {
	for _, status := range []int{200, 404, 401, 403, 429, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				fmt.Fprint(w, "User-agent: *\nDisallow: /private\nAllow: /private/open\n")
			}))
			defer server.Close()
			rules, err := Load(context.Background(), fetcher.New(5*time.Second, "GoCrawl"), server.URL)
			if status == 200 || status == 404 {
				if err != nil || !rules.TestAgent("/private/open", "GoCrawl") || rules.TestAgent("/private", "GoCrawl") != (status == 404) {
					t.Fatalf("unexpected rules for HTTP %d: %v", status, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), strconv.Itoa(status)) {
				t.Fatalf("expected HTTP %d error, got %v", status, err)
			}
		})
	}
}

func TestRulesRedirects(t *testing.T) {
	var externalHits atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalHits.Add(1)
	}))
	defer external.Close()
	for _, tc := range []struct {
		name     string
		location string
		wantErr  string
	}{
		{"five hops", "1", ""},
		{"six hops", "0", "too many redirects"},
		{"loop", "/robots.txt#again", "redirect loop"},
		{"different origin", external.URL, "outside origin"},
		{"credentials", "http://user@host.invalid/", "invalid destination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					w.Header().Set("Location", tc.location)
					w.WriteHeader(http.StatusFound)
					return
				}
				hop, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
				if err != nil {
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(500)
					return
				}
				if hop < 5 {
					http.Redirect(w, r, fmt.Sprintf("/%d", hop+1), http.StatusTemporaryRedirect)
					return
				}
				fmt.Fprint(w, "User-agent: *\nDisallow: /hidden\n")
			}))
			defer server.Close()
			rules, err := Load(context.Background(), fetcher.New(5*time.Second, "GoCrawl"), server.URL)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected %q, got %v", tc.wantErr, err)
				}
			} else if err != nil || rules.TestAgent("/hidden", "GoCrawl") {
				t.Fatalf("expected redirected rules to block /hidden, err=%v", err)
			}
		})
	}
	if externalHits.Load() != 0 {
		t.Fatal("followed an external rules redirect")
	}
}

func TestLoadWithPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := fetcher.New(time.Second, "GoCrawlTest")
	if _, err := LoadWithPolicy(context.Background(), client, server.URL, PolicyStrict); err == nil {
		t.Fatal("expected strict policy to fail on 503")
	}
	rules, err := LoadWithPolicy(context.Background(), client, server.URL, PolicyAllowOnError)
	if err != nil || !rules.TestAgent("/anything", "GoCrawlTest") {
		t.Fatalf("expected allow-on-error to allow crawling, rules=%v err=%v", rules, err)
	}
	rules, err = LoadWithPolicy(context.Background(), client, "http://127.0.0.1:0", PolicyIgnore)
	if err != nil || !rules.TestAgent("/anything", "GoCrawlTest") {
		t.Fatalf("expected ignore policy to allow without fetching, rules=%v err=%v", rules, err)
	}
}
