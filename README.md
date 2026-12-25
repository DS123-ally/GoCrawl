# GoCrawl

GoCrawl is a concurrent web crawler written in Go. It starts from seed URLs, follows links on those hosts, and saves results as JSON Lines, a JSON array or CSV.

## Build packages

The `Build packages` GitHub Actions workflow creates binaries for Windows, Linux and macOS on amd64 and arm64. It runs tests and vet before building. Start it from the Actions tab or trigger it by pushing a version tag matching `v*`. Download the artifact matching your operating system and architecture from the completed workflow run, then extract the package inside it. Windows packages use ZIP, and Linux and macOS packages use tar.gz. Each package contains the executable and this README, with a separate `.sha256` checksum file alongside it.

Run an extracted Windows binary from PowerShell using `./gocrawl.exe --url https://example.com --quiet`. On Linux and macOS, use `./gocrawl --url https://example.com --quiet`. Running a packaged binary requires no Go installation.

Use `./gocrawl.exe --version` on Windows or `./gocrawl --version` on Linux and macOS to see the release label, commit, UTC build time, target platform and Go version. This command works without seed URLs and exits before creating crawl output. Source builds default to `dev` with unknown commit and build time. Packaged builds embed the current Git commit and mark it `-dirty` when the source tree contains local edits.

To build a package locally, install Go and Python 3, then run the packaging script from the repository root.

```powershell
python scripts/package.py --os windows --arch amd64
python scripts/package.py --os linux --arch arm64
python scripts/package.py --os windows --arch amd64 --version v1.0.0
```

Packages are written to `output/packages`. Use `--output-dir` to choose another directory. The script cross-compiles with CGO disabled, so each executable can run on its target platform without a C runtime dependency.

The packaging workflow uses the version tag as the executable's release label. Manual branch builds and local packaging default to `dev`. Use the script's `--version` option to supply a label locally. Labels may contain letters, digits, dots, underscores, plus signs and hyphens, start with a letter or digit and contain at most 128 characters.

## Run

```powershell
go run ./cmd/crawler --url https://example.com --url https://example.org --workers 5 --max-pages 100 --depth 3
```

Results are displayed as JSON Lines in the terminal as each URL completes. The output file uses the selected format, defaulting to `output/pages.jsonl`. Records contain the URL, depth, HTTP status, page title, extracted links, fetch time, or an error such as a robots.txt block. Visit order can vary because requests run concurrently. Supply any complete HTTP or HTTPS seed URL using `--url`; results depend on whether that server permits and responds to the crawler.

Each requested page also reports `attempts` and `fetch_time_ms`. Attempts count page HTTP attempts, including retries. Fetch time totals time spent in those attempts, covering connection setup, headers and response body reads, in milliseconds with fractional precision. The clock runs during page requests, while robots lookups, rate-limit waits and retry backoff occur outside that interval. Cancellation preserves metrics from attempts already started.

Pages blocked before an HTTP attempt have zero request metrics. A sufficiently fast HTTP attempt can also measure zero duration at the system clock's resolution. Zero-valued metrics are omitted from JSON and JSON Lines. CSV appends `attempts` and `fetch_time_ms` after `fetched_at`, producing ten columns, and writes numeric zero for unstarted requests.

When a crawl finishes or stops, a statistics summary is printed to stderr. `fetched` counts successful URL results, including accepted redirects. `failed` counts final errors, including cancellation and blocked URLs. `robots_blocked` counts explicit robots rule denials within that failure total. A failed rules lookup counts as a failure.

`duplicates` counts repeated normalized seed, link and redirect URLs already reserved or pending for scheduling. Only links eligible for the crawl's host and depth are considered. URLs skipped solely because the page limit is full do not increment this counter. `peak_in_flight` measures simultaneous HTTP attempts, including robots.txt requests and retries. Retries contribute one final URL outcome. Fetched plus failed equals the visited count, including submitted jobs canceled before their requests started.

| Flag | Default | Purpose |
| --- | --- | --- |
| `-url` | optional | Seed HTTP(S) URL; repeat for multiple seeds |
| `-seeds` | alternative | Comma-separated HTTP(S) URLs |
| `-seed-file` | optional | UTF-8 text file containing one seed URL per line; repeat for multiple files |
| `-workers` | `5` | Maximum concurrent page requests |
| `-max-pages` | `100` | Maximum distinct URLs attempted |
| `-depth` | `3` | How far to follow links from a seed (`-max-depth` also works) |
| `-delay` | `1s` | Minimum spacing between page requests to one origin |
| `-timeout` | `10s` | HTTP request timeout |
| `-duration` | `0` | Maximum crawl duration, such as 30s or 2m; 0 disables the limit |
| `-retries` | `2` | Additional attempts for temporary failures, from 0 to 10 |
| `-user-agent` | `GoCrawl/0.1` | User agent for pages and robots.txt |
| `-format` | `jsonl` | File format, either jsonl, json or csv |
| `-quiet` | `false` | Save results while suppressing per-URL terminal records |
| `-version` | `false` | Print version and build metadata, then exit |
| `-include` | optional | Include URL paths matching a regular expression, repeatable |
| `-exclude` | optional | Exclude URL paths matching a regular expression, repeatable |
| `-header` | optional | Custom HTTP header as `Name: Value`, repeatable |
| `-cookie` | optional | Custom HTTP cookie as `name=value`, repeatable |
| `-sitemap` | `false` | Discover additional seed URLs from `robots.txt` `Sitemap:` directives and `/sitemap.xml` |
| `-scope` | `host` | Host crawl scope: `host`, `subdomains`, or `any` |
| `-checkpoint` | optional | Path to save crawl checkpoint JSON for resuming |
| `-resume` | optional | Path to resume an interrupted crawl from a checkpoint JSON |
| `-output` | `output/pages.<format>` | Output file, overwritten each run (appends for `jsonl` when resuming) |

```powershell
go run ./cmd/crawler --url https://example.com --format json
go run ./cmd/crawler --url https://example.com --format csv --output output/results.csv
go run ./cmd/crawler --url https://example.com --duration 30s --format json
go run ./cmd/crawler --url https://skywalking.apache.org/ --max-pages 20 --quiet
```

JSON output is an array finalized when the crawl finishes or is interrupted with Ctrl+C. CSV includes a header and stores the links list as JSON within one field. Unfetched pages have an empty CSV timestamp. All formats stream results to disk during the crawl.

Use `--quiet` to suppress per-URL JSON Lines on stdout. The selected output file still contains all results. Startup messages, errors and final statistics appear on stderr.

The `--duration` clock starts when crawling begins. At the deadline, active HTTP requests and pending waits are canceled, collected results are finalized, and the terminal reports `Crawl time limit reached.` with final statistics. Reaching this configured limit exits successfully. Final cleanup and file writes may finish after the deadline. The `--timeout` flag applies to each individual request attempt.

You can supply starting URLs in a UTF-8 text file. Put one complete HTTP(S) URL on each line. Blank lines and lines starting with `#` are ignored. Both Windows and Unix line endings are supported, including a UTF-8 byte-order mark at the start of the file. Keep each line below 64 KiB. URL fragments and query strings are preserved for normal URL validation and normalization.

```text
# urls.txt
https://www.thedinesh.tech/
https://example.com/
```

```powershell
go run ./cmd/crawler --seed-file urls.txt --format csv
```

Repeat `--seed-file` to combine files or mix it with `--url` and `--seeds`. Seeds are combined in flag order and deduplicated by the scheduler. At least one seed URL is required across all inputs. Missing files, unreadable files and invalid URLs fail validation before the output file is opened.

URL filters use Go regular expressions against the decoded URL path. Matching is case-sensitive by default. Use `(?i)` for case-insensitive matching and `^` or `$` to anchor a pattern. Query strings and fragments do not affect path matching. Multiple includes accept a path matching any include pattern, and a matching exclusion takes precedence. With no includes, all paths are eligible for exclusion checks.

```powershell
go run ./cmd/crawler --url https://skywalking.apache.org/docs/ --include '^/docs(/|$)' --max-pages 20 --duration 60s --quiet
go run ./cmd/crawler --url https://skywalking.apache.org/ --exclude '^/downloads(/|$)' --exclude '(?i)\.(png|jpg|jpeg|gif|webp|pdf)$' --max-pages 20 --quiet
```

Filters apply to seed URLs, discovered links and page redirect destinations. Start from an included seed such as `/docs/` when using a documentation-only filter. Filtered seeds and links consume no page slots and create no result records. A redirect to an excluded destination records `redirect excluded by URL filters` on the source result and counts as a failure. Extracted links remain available in each page's links field. Rules requests for `robots.txt` remain enabled. Invalid or empty filter expressions fail validation before the output file opens. When every seed is filtered out, the crawl produces an empty output and reports zero visited URLs.

```mermaid
flowchart TD
    A[Seed URLs] --> B[Deduplicated queue]
    B --> C[Buffered jobs channel]
    C --> W[Fixed worker goroutines]
    W --> D[Robots and host rate limit]
    D --> E[Fetch and extract links]
    E --> F[JSON Lines output]
    E --> B
```

Only seed hosts are followed. Fragments are removed when deduplicating URLs. The scheduler processes one crawl depth at a time, fetching pages concurrently within each depth. This ensures a page discovered through multiple paths is visited at its shortest link depth. The HTTP fetcher rejects response bodies larger than 5 MiB and records HTTP errors, blocked URLs and other failures in the output. Redirects return to the scheduler, which checks their destination, uses the same depth, enforces the page cap and sends accepted destinations back through robots.txt and rate checks. Redirect chains stop after five hops.

GoCrawl loads `robots.txt` once per origin (scheme, host and port) per crawl. It follows up to five redirects within that origin. A missing file (404) allows crawling. Redirect loops, changes of origin, HTTP 401, 403, 429, server errors and failed lookups block page requests for that origin. Other origins can load their rules concurrently.

Workers share a request limit for each origin. GoCrawl uses the longer of `--delay` and the `Crawl-delay` for the matching user agent in `robots.txt`. For example, with `--delay 500ms` and `Crawl-delay: 2`, page requests start at least two seconds apart. Setting `--delay 0` still respects the site's delay. Rules requests are separate.

The parser extracts titles and HTTP(S) anchor links from static HTML and XHTML. It resolves relative links (including an HTML `base` element), removes fragments and preserves query strings. Non-HTML responses are recorded without extracting links. JavaScript is not executed.

## Test

GoCrawl retries request timeouts, temporary network errors, interrupted response reads and HTTP 408, 429, 500, 502, 503 and 504. Backoff starts at one second and doubles to a maximum of 32 seconds. A longer `Retry-After` value takes precedence, supporting seconds and HTTP dates. Each attempt has its own `--timeout`, so the total time for one URL may be longer. Ctrl+C cancels backoff immediately. Page retries share the origin's rate limiter and produce one final result per URL. Robots.txt requests also use the retry budget for each redirect hop.

Press Ctrl+C to interrupt a crawl. GoCrawl cancels active HTTP requests and rate-limit waits, drains results for submitted jobs and closes the output file before reporting the saved result count. Pending pages are discarded. An output write error also stops the crawl and is returned to the terminal.

```powershell
go test ./...
```

The full suite includes `TestCLIEndToEnd`, which builds the executable and crawls a local HTTP fixture. It checks all file formats, terminal records, statistics, robots exclusions and validation errors. To run that check alone, use `go test -v -run '^TestCLIEndToEnd$' -count=1 -timeout 120s ./cmd/crawler`. The `-short` flag skips this executable test.

The GitHub Actions workflow in `.github/workflows/ci.yml` runs the full suite and `go vet` on Linux and Windows for pushes and pull requests. Linux runs include the race detector. Both platforms report coverage and upload a `coverage-<runner>` artifact containing `coverage.out`. The workflow uses the Go version declared in `go.mod`. View results in the repository's Actions tab after pushing the workflow.

Run concurrency checks and produce a local coverage report with the following commands. The quoted coverage arguments work in PowerShell and Bash.

```powershell
go test -race -covermode=atomic '-coverprofile=coverage.out' -count=1 -timeout 180s ./...
go tool cover '-func=coverage.out'
```

Race detection requires CGO and a compatible C compiler. It checks concurrency in code paths exercised during a run. [Go race detector documentation](https://go.dev/doc/articles/race_detector).
