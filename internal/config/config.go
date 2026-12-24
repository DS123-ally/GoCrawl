package config

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
)

// Config holds the options for a single crawl.
type Config struct {
	Seeds                       []string
	Workers, MaxPages, MaxDepth int
	Retries                     int
	Delay, Timeout              time.Duration
	Duration                    time.Duration
	UserAgent, Output           string
	Format                      string
}

// Parse parses CLI arguments without exiting the program, making validation testable.
func Parse(args []string, diagnostics io.Writer) (Config, error) {
	var cfg Config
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
	fs.IntVar(&cfg.Workers, "workers", 5, "maximum concurrent requests")
	fs.IntVar(&cfg.MaxPages, "max-pages", 100, "maximum URLs to visit")
	fs.IntVar(&cfg.MaxDepth, "depth", 3, "maximum link depth from each seed")
	fs.IntVar(&cfg.MaxDepth, "max-depth", 3, "alias for -depth")
	fs.DurationVar(&cfg.Delay, "delay", time.Second, "minimum interval between page requests per origin (robots.txt may increase it)")
	fs.DurationVar(&cfg.Timeout, "timeout", 10*time.Second, "HTTP request timeout")
	fs.DurationVar(&cfg.Duration, "duration", 0, "maximum crawl duration (0 disables the limit)")
	fs.IntVar(&cfg.Retries, "retries", 2, "additional attempts for temporary request failures (0 to 10)")
	fs.StringVar(&cfg.UserAgent, "user-agent", "GoCrawl/0.1", "crawler user agent")
	fs.StringVar(&cfg.Output, "output", "", "output file path (default output/pages.<format>)")
	fs.StringVar(&cfg.Format, "format", "jsonl", "output format: jsonl, json or csv")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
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
	return cfg, cfg.Validate()
}

func (c Config) Validate() error {
	if len(c.Seeds) == 0 {
		return fmt.Errorf("at least one seed URL is required; use --url")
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
	if c.Retries < 0 || c.Retries > 10 {
		return fmt.Errorf("retries must be between 0 and 10")
	}
	if strings.TrimSpace(c.UserAgent) == "" {
		return fmt.Errorf("user-agent cannot be empty")
	}
	if strings.TrimSpace(c.Output) == "" {
		return fmt.Errorf("output cannot be empty")
	}
	if c.Format != "jsonl" && c.Format != "json" && c.Format != "csv" {
		return fmt.Errorf("format must be jsonl, json or csv")
	}
	return nil
}
