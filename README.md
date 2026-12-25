# GoCrawl

GoCrawl is a concurrent, polite web crawler written in Go. Starting from one or more HTTP(S) seed URLs, it traverses links breadth-first by depth, respects `robots.txt` and per-origin rate limits, and streams results to JSON Lines, JSON, or CSV.

## Features

- **Concurrent & polite**: Fixed worker pool with per-origin rate limiting, `robots.txt` compliance, and `Crawl-delay` support.
- **Flexible inputs**: Pass seeds via `--url`, `--seeds`, `--seed-file`, or discover them automatically with `--sitemap`.
- **Scoped & filtered**: Restrict crawls by host (`host`, `subdomains`, `any`) and regex path rules (`--include`, `--exclude`).
- **Resilient**: Exponential backoff retries (with `Retry-After` support), configurable request timeouts, max crawl duration, and `--checkpoint` / `--resume` support.
- **Multiple outputs**: Stream results to `jsonl`, `json`, or `csv` with per-page `attempts` and `fetch_time_ms` metrics.
- **Cross-platform binaries**: Prebuilt CGO-free packages for Windows, Linux, and macOS (`amd64` and `arm64`).

## Contents

- [Quick Start](#quick-start)
- [CLI Reference](#cli-reference)
- [Seeds, Filtering & Scope](#seeds-filtering--scope)
- [Headers, Cookies & Checkpoints](#headers-cookies--checkpoints)
- [Output Formats & Metrics](#output-formats--metrics)
- [Architecture & Politeness](#architecture--politeness)
- [Prebuilt Packages & Local Builds](#prebuilt-packages--local-builds)
- [Testing & CI](#testing--ci)

---

## Quick Start

Run directly with Go:

```powershell
go run ./cmd/crawler --url https://example.com --url https://example.org --workers 5 --max-pages 100 --depth 3
```

Or run a prebuilt binary (no Go installation required):

```powershell
# Windows (PowerShell)
./gocrawl.exe --url https://example.com --quiet

# Linux / macOS
./gocrawl --url https://example.com --quiet
```

Check version and build metadata:

```powershell
./gocrawl.exe --version   # Windows
./gocrawl --version       # Linux / macOS
```

> **Note:** `--version` works without seed URLs and exits before creating any output files. Source builds default to `dev` with unknown commit and build time, while packaged builds embed the Git commit (suffixed with `-dirty` if the working tree has local edits).

---

## CLI Reference

| Flag | Default | Purpose |
| --- | --- | --- |
| `-url` | optional | Seed HTTP(S) URL; repeat for multiple seeds |
| `-seeds` | alternative | Comma-separated HTTP(S) URLs |
| `-seed-file` | optional | UTF-8 text file with one seed URL per line; repeat for multiple files |
| `-workers` | `5` | Maximum concurrent page requests |
| `-max-pages` | `100` | Maximum distinct URLs attempted |
| `-depth` | `3` | Maximum link depth from each seed (`-max-depth` also works) |
| `-delay` | `1s` | Minimum spacing between page requests to one origin |
| `-timeout` | `10s` | HTTP request timeout per attempt |
| `-duration` | `0` | Maximum crawl duration (e.g., `30s`, `2m`); `0` disables the limit |
| `-retries` | `2` | Additional attempts for temporary failures (`0` to `10`) |
| `-user-agent` | `GoCrawl/0.1` | User agent for pages and `robots.txt` |
| `-format` | `jsonl` | Output file format: `jsonl`, `json`, or `csv` |
| `-output` | `output/pages.<format>` | Output file path, overwritten each run (appends for `jsonl` when resuming) |
| `-quiet` | `false` | Suppress per-URL JSON Lines on stdout while still writing the output file |
| `-scope` | `host` | Host crawl scope: `host`, `subdomains`, or `any` |
| `-sitemap` | `false` | Discover additional seed URLs from `robots.txt` `Sitemap:` directives and `/sitemap.xml` |
| `-include` | optional | Include URL paths matching a Go regular expression (repeatable) |
| `-exclude` | optional | Exclude URL paths matching a Go regular expression (repeatable) |
| `-header` | optional | Custom HTTP header as `Name: Value` (repeatable) |
| `-cookie` | optional | Custom HTTP cookie as `name=value` (repeatable) |
| `-checkpoint` | optional | Path to save crawl checkpoint JSON for resuming |
| `-resume` | optional | Path to resume an interrupted crawl from a checkpoint JSON |
| `-version` | `false` | Print version and build metadata, then exit |

---

## Seeds, Filtering & Scope

### Seed Files

Supply starting URLs in a UTF-8 text file (one complete HTTP/HTTPS URL per line). Blank lines and `#` comments are ignored, both Windows (`CRLF`) and Unix (`LF`) line endings are supported (including a UTF-8 BOM), and each line must be under 64 KiB. Fragments and query strings are preserved for validation and normalization.

```text
# urls.txt
https://www.thedinesh.tech/
https://example.com/
```

```powershell
go run ./cmd/crawler --seed-file urls.txt --format csv
```

You can repeat `--seed-file` or combine it with `--url` and `--seeds`. Seeds are merged in flag order and deduplicated by the scheduler. At least one seed URL is required (unless resuming from a checkpoint). Missing/unreadable files or invalid URLs fail validation before the output file is opened.

### URL Filters (`--include` / `--exclude`)

URL filters evaluate Go regular expressions against the decoded URL path (query strings and fragments are ignored). Matching is case-sensitive by default; use `(?i)` for case-insensitive matching and `^` / `$` to anchor patterns.

- Multiple `--include` patterns match if **any** pattern matches.
- Any matching `--exclude` pattern takes precedence over `--include`.
- With no `--include` patterns, all paths are eligible for exclusion checks.

```powershell
# Crawl only under /docs/
go run ./cmd/crawler --url https://skywalking.apache.org/docs/ --include '^/docs(/|$)' --max-pages 20 --duration 60s --quiet

# Exclude downloads and static media assets
go run ./cmd/crawler --url https://skywalking.apache.org/ --exclude '^/downloads(/|$)' --exclude '(?i)\.(png|jpg|jpeg|gif|webp|pdf)$' --max-pages 20 --quiet
```

Filters apply to seed URLs, discovered links, and redirect destinations:
- Filtered seeds and links consume no page slots and emit no result records.
- Redirects to excluded destinations record `redirect excluded by URL filters` on the source result and count as failures.
- Extracted links remain listed on each page's `links` field, and `robots.txt` fetches remain enabled.
- Invalid or empty filter expressions fail validation before the output file opens. If all seeds are filtered out, the crawl exits cleanly with empty output and zero visited URLs.

### Crawl Scope & Sitemaps

- **`--scope`**: Controls which hosts are followed:
  - `host` (default): Only exact seed hosts.
  - `subdomains`: Seed hosts and their subdomains.
  - `any`: Follow links to any host.
- **`--sitemap`**: Fetches `Sitemap:` directives from `robots.txt` and falls back to `/sitemap.xml` on seed origins to discover additional seed URLs (subject to `--scope` and URL filters).

---

## Headers, Cookies & Checkpoints

### Custom Headers & Cookies

Pass custom request headers or cookies for authenticated or customized crawls:

```powershell
go run ./cmd/crawler --url https://example.com --header "Accept-Language: en-US" --cookie "session=abc123"
```

### Checkpoints & Resuming

Save progress periodically and at the end of a crawl with `--checkpoint`, then resume later with `--resume`:

```powershell
# Start a crawl with checkpointing
go run ./cmd/crawler --url https://example.com --checkpoint output/state.json

# Resume from the saved checkpoint (appends when --format is jsonl)
go run ./cmd/crawler --resume output/state.json --checkpoint output/state.json
```

---

## Output Formats & Metrics

Results stream to disk during the crawl and are printed to stdout as JSON Lines unless `--quiet` is set:

```powershell
go run ./cmd/crawler --url https://example.com --format json
go run ./cmd/crawler --url https://example.com --format csv --output output/results.csv
go run ./cmd/crawler --url https://example.com --duration 30s --format json
```

- **JSONL** (`jsonl`): One JSON object per line, streamed as each URL completes.
- **JSON** (`json`): A JSON array finalized when the crawl finishes or is interrupted with `Ctrl+C`.
- **CSV** (`csv`): Includes a header row and stores extracted `links` as a JSON array within one column. Unfetched pages have an empty `fetched_at` timestamp.

### Per-Page Timing & Attempt Metrics

Each record includes:
- `attempts`: Total HTTP attempts for the page, including retries.
- `fetch_time_ms`: Total time spent in HTTP attempts (connection setup, headers, and body reads) in fractional milliseconds. Excludes `robots.txt` lookups, rate-limit waits, and retry backoff. Cancellation preserves metrics from attempts already started.

Pages blocked before an HTTP attempt (or faster than system clock resolution) have zero metrics. Zero-valued metrics are omitted in JSON/JSONL, while CSV appends `attempts` and `fetch_time_ms` after `fetched_at` (10 columns total, writing `0` for unstarted requests).

### Crawl Summary Statistics

When a crawl finishes or stops, a summary is printed to `stderr`:

| Metric | Meaning |
| --- | --- |
| `fetched` | Successful URL results, including accepted redirects |
| `failed` | Final errors, including cancellations and blocked URLs |
| `robots_blocked` | Explicit `robots.txt` rule denials (counted within `failed`) |
| `duplicates` | Repeated normalized seed, link, and redirect URLs already reserved or pending (excludes URLs skipped solely due to `--max-pages`) |
| `peak_in_flight` | Peak simultaneous HTTP attempts, including `robots.txt` requests and retries |

`fetched + failed` equals the total visited count, including submitted jobs canceled before their requests started.

---

## Architecture & Politeness

```mermaid
flowchart TD
    A[Seed URLs] --> B[Deduplicated queue]
    B --> C[Buffered jobs channel]
    C --> W[Fixed worker goroutines]
    W --> D[Robots and host rate limit]
    D --> E[Fetch and extract links]
    E --> F[Output writer]
    E --> B
```

- **Breadth-first scheduling**: Processes one depth level at a time concurrently within each depth so pages discovered via multiple paths are visited at their shortest link depth. URL fragments are stripped during deduplication.
- **Response & redirect limits**: Rejects response bodies larger than 5 MiB. Redirects return to the scheduler at the same depth, respect `--max-pages`, re-check `robots.txt` and rate limits, and stop after 5 hops.
- **`robots.txt` & rate limiting**: Loads `robots.txt` once per origin (scheme, host, port) and follows up to 5 same-origin redirects. A `404` allows crawling; redirect loops, cross-origin redirects, `401`/`403`/`429`, server errors, and failed lookups block that origin. Workers share a per-origin limiter using the longer of `--delay` and the matching `Crawl-delay` (so `--delay 0` still honors `Crawl-delay`).
- **HTML parsing**: Extracts titles and HTTP(S) `<a>` links from static HTML/XHTML, resolving relative URLs (including `<base>`), stripping fragments, and preserving query strings. Non-HTML responses are recorded without link extraction. JavaScript is not executed.
- **Retries & backoff**: Retries timeouts, temporary network errors, interrupted reads, and HTTP `408`, `429`, `500`, `502`, `503`, and `504`. Backoff starts at `1s` and doubles up to `32s` (or uses a longer `Retry-After` header in seconds or HTTP-date format). Each attempt has its own `--timeout`.
- **Timeouts & graceful shutdown**: `--duration` starts when crawling begins; at the deadline, active requests and waits are canceled, results are finalized, and `Crawl time limit reached.` is reported with exit status `0`. Pressing `Ctrl+C` cancels active requests and backoff immediately, drains submitted jobs, and closes the output file cleanly. Output write errors stop the crawl and return an error.

---

## Prebuilt Packages & Local Builds

### GitHub Actions Releases

The `Build packages` workflow (`.github/workflows/packages.yml`) runs `go test` and `go vet` before building binaries for Windows, Linux, and macOS on `amd64` and `arm64`. Trigger it manually from the **Actions** tab or by pushing a tag matching `v*`.

- Windows packages are `.zip`; Linux and macOS packages are `.tar.gz`.
- Each archive contains the executable and this `README.md`, alongside a `.sha256` checksum file.

### Building Locally

Requires Go and Python 3. Run `scripts/package.py` from the repository root:

```powershell
python scripts/package.py --os windows --arch amd64
python scripts/package.py --os linux --arch arm64
python scripts/package.py --os windows --arch amd64 --version v1.0.0
```

Packages are written to `output/packages` (override with `--output-dir`). The script cross-compiles with `CGO_ENABLED=0`, producing standalone binaries with no C runtime dependency. Version labels must start with a letter or digit, contain at most 128 characters, and use only `[A-Za-z0-9._+-]`.

---

## Testing & CI

Run the full test suite:

```powershell
go test ./...
```

Run only the end-to-end CLI test (builds the binary and crawls a local HTTP fixture; skipped under `-short`):

```powershell
go test -v -run '^TestCLIEndToEnd$' -count=1 -timeout 120s ./cmd/crawler
```

Run with the race detector and generate a coverage report (requires CGO and a C compiler; quoted arguments work in both PowerShell and Bash):

```powershell
go test -race -covermode=atomic '-coverprofile=coverage.out' -count=1 -timeout 180s ./...
go tool cover '-func=coverage.out'
```

See the [Go race detector documentation](https://go.dev/doc/articles/race_detector) for setup details.

The CI workflow (`.github/workflows/ci.yml`) runs `go vet` and `go test` across Linux (with `-race`) and Windows on pushes and pull requests using the Go version in `go.mod`, uploading `coverage-<runner>` (`coverage.out`) artifacts.
