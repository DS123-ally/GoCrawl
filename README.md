# GoCrawl

GoCrawl is a concurrent, polite web crawler written in Go. Starting from one or more HTTP(S) seed URLs, it traverses links breadth-first by depth, respects `robots.txt` and per-origin rate limits, optionally renders JavaScript-driven pages via headless Chromium, and streams results to JSON Lines, JSON, or CSV.

## Features

- **Concurrent & polite**: Fixed worker pool with per-origin rate limiting, configurable `robots.txt` policies (`strict`, `allow-on-error`, `ignore`), and `Crawl-delay` support.
- **Flexible seed inputs**: Pass seeds via `--url`, `--seeds`, `--seed-file`, or discover them automatically with `--sitemap`.
- **Scoped & filtered**: Restrict crawls by host (`host`, `subdomains`, `any`) and Go regular expression path rules (`--include`, `--exclude`).
- **Optional JS rendering & text extraction**: Render dynamic pages with headless Chrome/Edge/Chromium (`--render-js`) and extract visible page text (`--extract-text`).
- **Resilient**: Exponential backoff retries (with `Retry-After` support), configurable request timeouts, max crawl duration, and `--checkpoint` / `--resume` support.
- **Streaming outputs**: Write results to `jsonl`, `json`, or `csv` with per-page `attempts` and `fetch_time_ms` metrics.
- **Cross-platform binaries**: Prebuilt CGO-free packages for Windows, Linux, and macOS (`amd64` and `arm64`).

## Table of Contents

- [Installation](#installation)
- [Quick Start](#quick-start)
- [CLI Reference](#cli-reference)
- [Seeds, Filtering & Scope](#seeds-filtering--scope)
- [JavaScript Rendering & Text Extraction](#javascript-rendering--text-extraction)
- [Headers, Cookies & Checkpoints](#headers-cookies--checkpoints)
- [Output Formats & Metrics](#output-formats--metrics)
- [Architecture & Politeness](#architecture--politeness)
- [Prebuilt Packages & Local Builds](#prebuilt-packages--local-builds)
- [Testing & CI](#testing--ci)

---

## Installation

### Option 1: Prebuilt Binary (Recommended for End Users)

Download the archive for your OS and architecture from Releases, extract it, and run the binary directly — no Go installation required.

**Linux (`amd64` / `arm64`):**

```bash
tar -xzf gocrawl-linux-amd64.tar.gz
chmod +x gocrawl
./gocrawl --version
# Optional: install globally
sudo mv gocrawl /usr/local/bin/
```

**macOS (Intel `amd64` / Apple Silicon `arm64`):**

```bash
tar -xzf gocrawl-darwin-arm64.tar.gz
chmod +x gocrawl
# If macOS Gatekeeper blocks the unsigned binary on first run:
xattr -d com.apple.quarantine ./gocrawl
./gocrawl --version
# Optional: install globally
sudo mv gocrawl /usr/local/bin/
```

**Windows (PowerShell):**

```powershell
Expand-Archive gocrawl-windows-amd64.zip -DestinationPath .\gocrawl
cd .\gocrawl
.\gocrawl.exe --version
```

### Option 2: Build from Source

Requires Go (`1.26+` per [`go.mod`](go.mod)):

**macOS / Linux:**

```bash
git clone https://github.com/DS123-ally/GoCrawl.git
cd GoCrawl
go build -o gocrawl ./cmd/crawler
```

**Windows (PowerShell):**

```powershell
git clone https://github.com/DS123-ally/GoCrawl.git
cd GoCrawl
go build -o gocrawl.exe ./cmd/crawler
```

Or install directly to your `GOBIN` (all platforms):

```bash
go install github.com/DS123-ally/GoCrawl/cmd/crawler@latest
```

> **Note:** Headless JavaScript rendering (`--render-js`) requires Google Chrome, Microsoft Edge, or Chromium installed on your system (or specified via `--browser-path`). Standard HTML crawling has no external runtime dependencies.

---

## Quick Start

Run directly with Go:

```bash
go run ./cmd/crawler --url https://example.com --url https://example.org --workers 5 --max-pages 100 --depth 3
```

Or run a built/prebuilt binary:

```bash
# Linux / macOS
./gocrawl --url https://example.com --quiet

# Windows (PowerShell)
./gocrawl.exe --url https://example.com --quiet
```

Check version and build metadata:

```bash
./gocrawl --version       # Linux / macOS
./gocrawl.exe --version   # Windows
```

> **Note:** `--version` works without seed URLs and exits before creating any output files. Source builds default to `dev` with unknown commit and build time, while packaged builds embed the Git commit (suffixed with `-dirty` if the working tree has local edits).

---

## CLI Reference

Go's flag parser accepts both `--flag` and `-flag` syntax.

### Seeds, Scope & Filtering

| Flag | Default | Description |
| --- | --- | --- |
| `--url` | optional | Seed HTTP(S) URL; repeat for multiple seeds |
| `--seeds` | optional | Comma-separated seed HTTP(S) URLs |
| `--seed-file` | optional | UTF-8 text file with one seed URL per line; repeat for multiple files |
| `--sitemap` | `false` | Discover additional seed URLs from `robots.txt` `Sitemap:` directives and `/sitemap.xml` |
| `--scope` | `host` | Host crawl scope: `host`, `subdomains`, or `any` |
| `--include` | optional | Include URL paths matching a Go regular expression (repeatable) |
| `--exclude` | optional | Exclude URL paths matching a Go regular expression (repeatable) |

### Concurrency, Politeness & Resilience

| Flag | Default | Description |
| --- | --- | --- |
| `--workers` | `5` | Maximum concurrent requests (`>= 1`) |
| `--max-pages` | `100` | Maximum distinct URLs attempted (`>= 1`) |
| `--depth` | `3` | Maximum link depth from each seed (`--max-depth` alias also works; `>= 0`) |
| `--delay` | `1s` | Minimum interval between page requests per origin (`robots.txt` `Crawl-delay` may increase it) |
| `--timeout` | `10s` | HTTP request timeout per attempt |
| `--duration` | `0` | Maximum crawl duration (e.g., `30s`, `2m`); `0` disables the limit |
| `--retries` | `2` | Additional attempts for temporary request failures (`0` to `10`) |
| `--max-body-bytes` | `5242880` | Maximum response body size in bytes (default 5 MiB) |
| `--robots-policy` | `strict` | `robots.txt` error handling: `strict`, `allow-on-error`, or `ignore` |
| `--user-agent` | `GoCrawl/0.1` | User agent for page requests and `robots.txt` |

### Output, Rendering & State

| Flag | Default | Description |
| --- | --- | --- |
| `--format` | `jsonl` | Output file format: `jsonl`, `json`, `csv`, or `table` |
| `--output` | `output/pages.<format>` | Output file path, overwritten each run (appends for `jsonl` when resuming) |
| `--quiet` | `false` | Save results to file without printing per-URL JSON Lines to `stdout` |
| `--progress` | `false` | Print periodic crawl progress updates (`fetched`, `failed`, `in_flight`, `queue_size`, `depth`, `pages_per_sec`) to `stderr` |
| `--progress-interval` | `2s` | Interval between progress updates when `--progress` is enabled |
| `--log-level` | `info` | Structured log level on `stderr`: `debug`, `info`, `warn`, or `error` |
| `--log-format` | `text` | Structured log format on `stderr`: `text` or `json` |
| `--extract-text` | `false` | Extract visible text content from HTML pages |
| `--render-js` | `false` | Render JavaScript-driven pages using headless Chromium/Edge/Chrome |
| `--render-wait` | `0` | Additional wait duration after page load when `--render-js` is enabled |
| `--browser-path` | `""` | Path to Chrome/Edge/Chromium executable for `--render-js` |
| `--header` | optional | Custom HTTP header as `Name: Value` (repeatable) |
| `--cookie` | optional | Custom HTTP cookie as `name=value` (repeatable) |
| `--checkpoint` | optional | Path to save crawl checkpoint JSON for resuming |
| `--resume` | optional | Path to resume an interrupted crawl from a checkpoint JSON |
| `--version` | `false` | Print version and build metadata, then exit |

---

## Seeds, Filtering & Scope

### Seed Files

Supply starting URLs in a UTF-8 text file (one complete HTTP/HTTPS URL per line). Blank lines and `#` comments are ignored, both Windows (`CRLF`) and Unix (`LF`) line endings are supported (including a UTF-8 BOM), and each line must be under 64 KiB. Fragments and query strings are preserved for validation and normalization.

```text
# urls.txt
https://www.thedinesh.tech/
https://example.com/
```

```bash
go run ./cmd/crawler --seed-file urls.txt --format csv
```

You can repeat `--seed-file` or combine it with `--url` and `--seeds`. Seeds are merged in flag order and deduplicated by the scheduler. At least one seed URL is required unless resuming from a checkpoint. Missing/unreadable files or invalid URLs fail validation before the output file is opened.

### URL Filters (`--include` / `--exclude`)

URL filters evaluate Go regular expressions against the decoded URL path (query strings and fragments are ignored). Matching is case-sensitive by default; use `(?i)` for case-insensitive matching and `^` / `$` to anchor patterns.

- Multiple `--include` patterns match if **any** pattern matches.
- Any matching `--exclude` pattern takes precedence over `--include`.
- With no `--include` patterns, all paths are eligible for exclusion checks.

```bash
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

## JavaScript Rendering & Text Extraction

### Headless Browser Rendering (`--render-js`)

For single-page applications (SPAs) or pages that populate content/links dynamically via JavaScript, enable `--render-js`:

```bash
go run ./cmd/crawler --url https://example.com --render-js --render-wait 1s --quiet
```

- Auto-discovers Chrome, Edge, or Chromium on your system:
  - **macOS**: `/Applications/Google Chrome.app`, `/Applications/Microsoft Edge.app`, `/Applications/Chromium.app`, or `google-chrome` / `chromium` on `PATH`
  - **Linux**: `google-chrome`, `chromium`, `chromium-browser`, or `microsoft-edge` on `PATH`
  - **Windows**: `msedge.exe` or `chrome.exe` on `PATH` or standard Program Files paths
- Or specify a custom binary explicitly with `--browser-path`:

```bash
# macOS
./gocrawl --url https://example.com --render-js --browser-path "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

# Linux
./gocrawl --url https://example.com --render-js --browser-path /usr/bin/chromium

# Windows (PowerShell)
.\gocrawl.exe --url https://example.com --render-js --browser-path "C:\Program Files\Google\Chrome\Application\chrome.exe"
```

- Shares one headless browser process across worker tabs, honoring `--timeout`, `--user-agent`, `--header`, `--cookie`, and `--max-body-bytes`.
- Use `--render-wait` to wait briefly after page load for asynchronous client-side rendering to settle.

### Visible Text Extraction (`--extract-text`)

Pass `--extract-text` to extract readable visible text from HTML pages:

```bash
go run ./cmd/crawler --url https://example.com --extract-text --format jsonl
```

- In `jsonl` and `json` outputs, adds the `"text"` field when non-empty.
- In `csv` output, appends a `text` column after `fetch_time_ms` (11 columns total).

---

## Headers, Cookies & Checkpoints

### Custom Headers & Cookies

Pass custom request headers or cookies for authenticated or customized crawls:

```bash
go run ./cmd/crawler --url https://example.com --header "Accept-Language: en-US" --cookie "session=abc123"
```

### Checkpoints & Resuming

Save progress periodically and at the end of a crawl with `--checkpoint`, then resume later with `--resume`:

```bash
# Start a crawl with checkpointing
go run ./cmd/crawler --url https://example.com --checkpoint output/state.json

# Resume from the saved checkpoint (appends when --format is jsonl)
go run ./cmd/crawler --resume output/state.json --checkpoint output/state.json
```

---

## Output Formats & Metrics

Results stream to disk during the crawl and are printed to `stdout` as JSON Lines unless `--quiet` is set:

```bash
go run ./cmd/crawler --url https://example.com --format json
go run ./cmd/crawler --url https://example.com --format csv --output output/results.csv
go run ./cmd/crawler --url https://example.com --duration 30s --format json
```

- **JSONL** (`jsonl`): One JSON object per line, streamed as each URL completes.
- **JSON** (`json`): A JSON array finalized when the crawl finishes or is interrupted with `Ctrl+C`.
- **CSV** (`csv`): Includes a header row (`url,depth,status,title,links,redirect_url,error,fetched_at,attempts,fetch_time_ms`, plus `text` when `--extract-text` is enabled) and stores extracted `links` as a JSON array within one column. Unfetched pages have an empty `fetched_at` timestamp.
- **Table** (`table`): Aligned plain-text table (`DEPTH`, `STATUS`, `ATTEMPTS`, `TIME_MS`, `LINKS`, `URL`, `TITLE`, `ERROR`, plus `TEXT` with `--extract-text`) written to both the output file and `stdout` (unless `--quiet` is set).

### Example JSONL Record

```json
{
  "url": "https://example.com/",
  "depth": 0,
  "status": 200,
  "title": "Example Domain",
  "links": ["https://www.iana.org/domains/example"],
  "fetched_at": "2026-12-28T05:21:18Z",
  "attempts": 1,
  "fetch_time_ms": 142.35
}
```

### Per-Page Timing & Attempt Metrics

Each record includes:

- `attempts`: Total HTTP attempts for the page, including retries.
- `fetch_time_ms`: Total time spent in HTTP attempts (connection setup, headers, and body reads) in fractional milliseconds. Excludes `robots.txt` lookups, rate-limit waits, and retry backoff. Cancellation preserves metrics from attempts already started.

Pages blocked before an HTTP attempt (or faster than system clock resolution) have zero metrics. Zero-valued metrics are omitted in JSON/JSONL, while CSV writes `0` for unstarted requests.

### Crawl Summary Statistics

When a crawl finishes or stops, a summary is printed to `stderr`:

| Metric | Meaning |
| --- | --- |
| `fetched` | Successful URL results, including accepted redirects |
| `failed` | Final errors, including cancellations and blocked URLs |
| `robots_blocked` | Explicit `robots.txt` rule denials (counted within `failed`) |
| `duplicates` | Repeated normalized seed, link, and redirect URLs already reserved or pending (excludes URLs skipped solely due to `--max-pages`) |
| `peak_in_flight` | Peak simultaneous attempts, including `robots.txt` requests and retries |

`fetched + failed` equals the total visited count, including submitted jobs canceled before their requests started.

---

## Architecture & Politeness

```mermaid
flowchart TD
    A[Seed URLs] --> B[Deduplicated queue]
    B --> C[Buffered jobs channel]
    C --> W[Fixed worker goroutines]
    W --> D[Robots and host rate limit]
    D --> E[Fetch or render and extract links]
    E --> F[Output writer]
    E --> B
```

- **Breadth-first scheduling**: Processes one depth level at a time concurrently within each depth so pages discovered via multiple paths are visited at their shortest link depth. URL fragments are stripped during deduplication.
- **Response & redirect limits**: Rejects response bodies larger than `--max-body-bytes` (default 5 MiB). Redirects return to the scheduler at the same depth, respect `--max-pages`, re-check `robots.txt` and rate limits, and stop after 5 hops.
- **`robots.txt` & rate limiting**: Loads `robots.txt` once per origin (scheme, host, port) and follows up to 5 same-origin redirects. Under `--robots-policy strict` (default), a `404` allows crawling while redirect loops, cross-origin redirects, `401`/`403`/`429`, server errors, and failed lookups block that origin; `allow-on-error` allows crawling when `robots.txt` fails to load; `ignore` skips `robots.txt` checks. Workers share a per-origin limiter using the longer of `--delay` and the matching `Crawl-delay` (so `--delay 0` still honors `Crawl-delay`).
- **HTML parsing**: Extracts titles, optional visible text, and HTTP(S) `<a>` links from static HTML/XHTML (or rendered DOM when `--render-js` is enabled), resolving relative URLs (including `<base>`), stripping fragments, and preserving query strings. Non-HTML responses are recorded without link extraction.
- **Retries & backoff**: Retries timeouts, temporary network errors, interrupted reads, and HTTP `408`, `429`, `500`, `502`, `503`, and `504`. Backoff starts at `1s` and doubles up to `32s` (or uses a longer `Retry-After` header in seconds or HTTP-date format). Each attempt has its own `--timeout`.
- **Timeouts & graceful shutdown**: `--duration` starts when crawling begins; at the deadline, active requests and waits are canceled, results are finalized, and `Crawl time limit reached.` is reported with exit status `0`. Pressing `Ctrl+C` cancels active requests and backoff immediately, drains submitted jobs, and closes the output file cleanly. Output write errors stop the crawl and return an error.

---

## Prebuilt Packages & Local Builds

### GitHub Actions Releases

The `Build packages` workflow (`.github/workflows/packages.yml`) runs `go test` and `go vet` before building binaries for Windows, Linux, and macOS on `amd64` and `arm64`. Trigger it manually from the **Actions** tab or by pushing a tag matching `v*`.

- Windows packages are `.zip`; Linux and macOS packages are `.tar.gz`.
- Each archive contains the executable and this `README.md`, alongside a `.sha256` checksum file.

### Building Locally

Requires Go and Python 3. Run [`scripts/package.py`](scripts/package.py) from the repository root (`python3` on macOS/Linux, `python` on Windows):

```bash
# macOS / Linux
python3 scripts/package.py --os darwin --arch arm64
python3 scripts/package.py --os linux --arch amd64

# Windows
python scripts/package.py --os windows --arch amd64 --version v1.0.0
```

Packages are written to `output/packages` (override with `--output-dir`). The script cross-compiles with `CGO_ENABLED=0`, producing standalone binaries with no C runtime dependency. Version labels must start with a letter or digit, contain at most 128 characters, and use only `[A-Za-z0-9._+-]`.

---

## Testing & CI

Run the full test suite:

```bash
go test ./...
```

Run only the end-to-end CLI test (builds the binary and crawls a local HTTP fixture; skipped under `-short`):

```bash
go test -v -run '^TestCLIEndToEnd$' -count=1 -timeout 120s ./cmd/crawler
```

Run with the race detector and generate a coverage report (requires CGO and a C compiler; quoted arguments work in both PowerShell and Bash):

```bash
go test -race -covermode=atomic '-coverprofile=coverage.out' -count=1 -timeout 180s ./...
go tool cover '-func=coverage.out'
```

See the [Go race detector documentation](https://go.dev/doc/articles/race_detector) for setup details.

The CI workflow (`.github/workflows/ci.yml`) runs `go vet` and `go test` across Linux (with `-race`) and Windows on pushes and pull requests using the Go version in `go.mod`, uploading `coverage-<runner>` (`coverage.out`) artifacts.
