// Package urlfilter selects crawl URLs by their decoded paths.
package urlfilter

import (
	"fmt"
	"net/url"
	"regexp"
)

// Filter is immutable after construction. Its zero value allows every path.
type Filter struct {
	include []*regexp.Regexp
	exclude []*regexp.Regexp
}

func New(include, exclude []string) (Filter, error) {
	includes, err := compile("include", include)
	if err != nil {
		return Filter{}, err
	}
	excludes, err := compile("exclude", exclude)
	if err != nil {
		return Filter{}, err
	}
	return Filter{include: includes, exclude: excludes}, nil
}

func compile(flag string, patterns []string) ([]*regexp.Regexp, error) {
	var rules []*regexp.Regexp
	for _, pattern := range patterns {
		if pattern == "" {
			return nil, fmt.Errorf("--%s pattern cannot be empty", flag)
		}
		rule, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid --%s pattern %q: %w", flag, pattern, err)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// Allows matches only the path. Query strings and fragments do not affect it.
func (f Filter) Allows(u *url.URL) bool {
	if u == nil {
		return false
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	for _, rule := range f.exclude {
		if rule.MatchString(path) {
			return false
		}
	}
	if len(f.include) == 0 {
		return true
	}
	for _, rule := range f.include {
		if rule.MatchString(path) {
			return true
		}
	}
	return false
}
