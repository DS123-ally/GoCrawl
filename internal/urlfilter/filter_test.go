package urlfilter

import (
	"net/url"
	"testing"
)

func TestPathFilters(t *testing.T) {
	filter, err := New([]string{`^/docs(/|$)`, `^/blog/`}, []string{`^/docs/private(/|$)`, `(?i)\.(png|jpg)$`})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://example.com/docs", true},
		{"https://example.com/docs/intro?q=photo.png#private", true},
		{"https://example.com/blog/post", true},
		{"https://example.com/docs/private", false},
		{"https://example.com/docs/private/secret", false},
		{"https://example.com/docs/photo.PNG", false},
		{"https://example.com/%64ocs/intro", true},
		{"https://example.com/docs%2Fprivate/secret", false},
		{"https://example.com/documentation?q=/docs", false},
		{"https://example.com/DOCS", false},
		{"https://example.com/", false},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := filter.Allows(u); got != tc.want {
				t.Fatalf("Allows=%t, want %t", got, tc.want)
			}
		})
	}
}

func TestFilterDefaultsAndValidation(t *testing.T) {
	u, _ := url.Parse("https://example.com")
	if !(Filter{}).Allows(u) || (Filter{}).Allows(nil) {
		t.Fatal("unexpected zero-value filter behavior")
	}
	root, err := New([]string{"^/$"}, nil)
	if err != nil || !root.Allows(u) {
		t.Fatal("empty URL path must match root")
	}
	excluded, err := New(nil, []string{"^/$"})
	if err != nil || excluded.Allows(u) {
		t.Fatal("exclude-only filter must reject root")
	}
	for _, pattern := range []string{"", "["} {
		if _, err := New([]string{pattern}, nil); err == nil {
			t.Fatalf("accepted invalid include %q", pattern)
		}
		if _, err := New(nil, []string{pattern}); err == nil {
			t.Fatalf("accepted invalid exclude %q", pattern)
		}
	}
}
