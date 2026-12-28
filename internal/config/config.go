package config

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/logger"
	"github.com/DS123-ally/GoCrawl/internal/urlfilter"
)

// Config holds the options for a single crawl.
type Config struct {
	Seeds                       []string
	Workers, MaxPages, MaxDepth int
	Retries                     int
	MaxBodyBytes                int64
	Delay, Timeout              time.Duration
	Duration                    time.Duration
	RenderWait                  time.Duration
	ProgressInterval            time.Duration
	UserAgent, Output           string
	Format                      string
	Scope                       string
	RobotsPolicy                string
	BrowserPath                 string
	LogLevel                    string
	LogFormat                   string
	Checkpoint, Resume          string
	Quiet                       bool
	Progress                    bool
	ShowVersion                 bool
	UseSitemap                  bool
	ExtractText                 bool
	RenderJS                    bool
	Headers                     http.Header
	Cookies                     []*http.Cookie
	Filters                     urlfilter.Filter
}

// Parse parses CLI arguments without exiting the program, making validation testable.
func Parse(args []string, diagnostics io.Writer) (Config, error) {
	var cfg Config
	var include, exclude []string
	fs := flag.NewFlagSet("crawler", flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	fs.Func("url", "seed HTTP(S) URL (repeatable)", func(value string) error {
		cfg.Seeds = append(cfg.Seeds, strings.TrimSpace(value))
		return nil
	})
	fs.Func("seeds", "comma-separated seed URLs", func(value string) error {
		for _, seed := range strings.Split(value, ",") {
			cfg.Seeds = append(cfg.Seeds, strings.TrimSpace(seed))
		}
		return nil
	})
	fs.Func("seed-file", "UTF-8 file with one seed URL per line (repeatable)", func(path string) error {
		file, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("open seed file %q: %w", path, err)
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		line := 0
		for scanner.Scan() {
			line++
			value := scanner.Text()
			if line == 1 {
				value = strings.TrimPrefix(value, "\uFEFF")
			}
			value = strings.TrimSpace(value)
			if value == "" || strings.HasPrefix(value, "#") {
				continue
			}
			cfg.Seeds = append(cfg.Seeds, value)
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("read seed file %q at line %d: %w", path, line+1, err)
		}
		return nil
	})
	fs.IntVar(&cfg.Workers, "workers", 5, "maximum concurrent requests")
	fs.IntVar(&cfg.MaxPages, "max-pages", 100, "maximum URLs to visit")
	fs.IntVar(&cfg.MaxDepth, "depth", 3, "maximum link depth from each seed")
	fs.IntVar(&cfg.MaxDepth, "max-depth", 3, "alias for -depth")
	fs.DurationVar(&cfg.Delay, "delay", time.Second, "minimum interval between page requests per origin (robots.txt may increase it)")
	fs.DurationVar(&cfg.Timeout, "timeout", 10*time.Second, "HTTP request timeout")
	fs.DurationVar(&cfg.Duration, "duration", 0, "maximum crawl duration (0 disables the limit)")
	fs.IntVar(&cfg.Retries, "retries", 2, "additional attempts for temporary request failures (0 to 10)")
	fs.Int64Var(&cfg.MaxBodyBytes, "max-body-bytes", 5*1024*1024, "maximum response body size in bytes")
	fs.StringVar(&cfg.UserAgent, "user-agent", "GoCrawl/0.1", "crawler user agent")
	fs.StringVar(&cfg.Output, "output", "", "output file path (default output/pages.<format>)")
	fs.StringVar(&cfg.Format, "format", "jsonl", "output format: jsonl, json, csv or table")
	fs.StringVar(&cfg.Scope, "scope", "host", "host crawl scope: host, subdomains or any")
	fs.StringVar(&cfg.RobotsPolicy, "robots-policy", "strict", "robots.txt error handling: strict, allow-on-error or ignore")
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "structured log level: debug, info, warn or error")
	fs.StringVar(&cfg.LogFormat, "log-format", "text", "structured log format: text or json")
	fs.StringVar(&cfg.Checkpoint, "checkpoint", "", "path to save crawl checkpoint JSON")
	fs.StringVar(&cfg.Resume, "resume", "", "path to resume crawl from a checkpoint JSON")
	fs.BoolVar(&cfg.Quiet, "quiet", false, "save results without printing per-URL records")
	fs.BoolVar(&cfg.Progress, "progress", false, "print periodic crawl progress updates to stderr")
	fs.DurationVar(&cfg.ProgressInterval, "progress-interval", 2*time.Second, "interval between progress updates when -progress is enabled")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version and build information")
	fs.BoolVar(&cfg.UseSitemap, "sitemap", false, "discover additional seed URLs from robots.txt Sitemap directives and /sitemap.xml")
	fs.BoolVar(&cfg.ExtractText, "extract-text", false, "extract visible text content from HTML pages")
	fs.BoolVar(&cfg.RenderJS, "render-js", false, "render JavaScript-driven pages using a headless Chromium/Edge/Chrome browser")
	fs.DurationVar(&cfg.RenderWait, "render-wait", 0, "additional wait after page load when -render-js is enabled")
	fs.StringVar(&cfg.BrowserPath, "browser-path", "", "path to Chrome/Edge/Chromium executable for -render-js")
	fs.Func("header", "custom HTTP header as 'Name: Value' (repeatable)", func(raw string) error {
		name, value, ok := strings.Cut(raw, ":")
		if !ok {
			return fmt.Errorf("invalid header %q: expected 'Name: Value'", raw)
		}
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !isValidHeaderName(name) {
			return fmt.Errorf("invalid header name %q", name)
		}
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("invalid header value for %q: contains newline", name)
		}
		if cfg.Headers == nil {
			cfg.Headers = make(http.Header)
		}
		cfg.Headers.Add(name, value)
		return nil
	})
	fs.Func("cookie", "custom HTTP cookie as 'name=value' (repeatable)", func(raw string) error {
		name, value, ok := strings.Cut(raw, "=")
		if !ok {
			return fmt.Errorf("invalid cookie %q: expected 'name=value'", raw)
		}
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !isValidHeaderName(name) || strings.Contains(name, "=") {
			return fmt.Errorf("invalid cookie name %q", name)
		}
		if strings.ContainsAny(value, "\r\n;") {
			return fmt.Errorf("invalid cookie value for %q", name)
		}
		cfg.Cookies = append(cfg.Cookies, &http.Cookie{Name: name, Value: value})
		return nil
	})
	fs.Func("include", "include URL paths matching this regular expression (repeatable)", func(pattern string) error {
		include = append(include, pattern)
		return nil
	})
	fs.Func("exclude", "exclude URL paths matching this regular expression (repeatable)", func(pattern string) error {
		exclude = append(exclude, pattern)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if cfg.ShowVersion {
		return cfg, nil
	}
	outputSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "output" {
			outputSet = true
		}
	})
	if !outputSet {
		cfg.Output = "output/pages." + cfg.Format
	}
	filters, err := urlfilter.New(include, exclude)
	if err != nil {
		return Config{}, err
	}
	cfg.Filters = filters
	return cfg, cfg.Validate()
}

func (c Config) Validate() error {
	if len(c.Seeds) == 0 && strings.TrimSpace(c.Resume) == "" {
		return fmt.Errorf("at least one seed URL is required; use --url, --seed-file or --resume")
	}
	for _, seed := range c.Seeds {
		u, err := url.Parse(seed)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return fmt.Errorf("invalid seed URL %q: expected HTTP or HTTPS without credentials", seed)
		}
	}
	if c.Workers < 1 {
		return fmt.Errorf("workers must be at least 1")
	}
	if c.MaxPages < 1 {
		return fmt.Errorf("max-pages must be at least 1")
	}
	if c.MaxDepth < 0 {
		return fmt.Errorf("depth cannot be negative")
	}
	if c.Delay < 0 {
		return fmt.Errorf("delay cannot be negative")
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("timeout must be positive")
	}
	if c.Duration < 0 {
		return fmt.Errorf("duration cannot be negative")
	}
	if c.RenderWait < 0 {
		return fmt.Errorf("render-wait cannot be negative")
	}
	if c.ProgressInterval < 0 || (c.Progress && c.ProgressInterval <= 0) {
		return fmt.Errorf("progress-interval must be positive")
	}
	if c.Retries < 0 || c.Retries > 10 {
		return fmt.Errorf("retries must be between 0 and 10")
	}
	if c.MaxBodyBytes < 1 {
		return fmt.Errorf("max-body-bytes must be positive")
	}
	if strings.TrimSpace(c.UserAgent) == "" {
		return fmt.Errorf("user-agent cannot be empty")
	}
	if strings.TrimSpace(c.Output) == "" {
		return fmt.Errorf("output cannot be empty")
	}
	if c.Format != "jsonl" && c.Format != "json" && c.Format != "csv" && c.Format != "table" {
		return fmt.Errorf("format must be jsonl, json, csv or table")
	}
	if c.Scope != "" && c.Scope != "host" && c.Scope != "subdomains" && c.Scope != "any" {
		return fmt.Errorf("scope must be host, subdomains or any")
	}
	if c.RobotsPolicy != "" && c.RobotsPolicy != "strict" && c.RobotsPolicy != "allow-on-error" && c.RobotsPolicy != "ignore" {
		return fmt.Errorf("robots-policy must be strict, allow-on-error or ignore")
	}
	if _, err := logger.New(io.Discard, c.LogLevel, c.LogFormat); err != nil {
		return err
	}
	return nil
}

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if isAlphaNum {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}
