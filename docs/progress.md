# GoCrawl progress

## Day 01 — CLI and data models (2026-12-23)

The initial prototype already included fetching, parsing, workers, scheduling, robots.txt and rate limiting in `cmd/crawler/main.go`. Day 01 brings its configuration and models into the planned package structure without removing those features.

- Added repeatable `--url` flags, the `--depth` flag and validation before opening the output file.
- Kept the existing `--seeds` and `--max-depth` flags compatible.
- Set defaults to 5 workers, 100 pages, depth 3, a 1-second host delay and a 10-second timeout.
- Added `models.Job`, `models.Result` and `models.CrawlStats`; the crawler now uses the job and result models. Statistics instrumentation will be added on Day 13.
- Retained the existing JSON Lines output and filename until the output formats are implemented on Day 12. Retry settings will be introduced with retry behavior on Day 11.
- Added configuration tests for multiple seeds, defaults, legacy flags and invalid input.

### Verification

```powershell
go test -count=1 ./...
go vet ./...
```

Both checks passed. The crawler integration test and all configuration tests passed; the models package contains only data definitions.

### Next: Day 02

Extract a shared, context-aware HTTP client into `internal/fetcher`, cap page bodies at 5 MiB, expose redirects without silently following them, and test success, HTTP errors, oversized bodies, redirects and timeouts using local servers. Later milestones still need their dedicated acceptance tests even where prototype behavior exists.

## Day 02 — HTTP fetcher (2026-12-23)

- Added `internal/fetcher.Client`, a reusable HTTP client with request context, timeout, user agent, and response body closure.
- Reject bodies larger than 5 MiB, including chunked responses with no declared length. Preserve status metadata when body reads fail.
- Return redirects as response metadata rather than following them inside the HTTP client. The scheduler reviews destination scope, deduplication, page cap and a five-hop limit. Redirect destinations retain the original depth and pass through the existing robots.txt and rate checks.
- Use the fetcher for page and robots.txt requests. Until robots.txt redirect handling is implemented, a redirected rules response prevents crawling that origin.
- Record HTTP errors in the structured result instead of parsing error pages.
- Added local HTTP tests for 200, 404, oversized response, redirects, timeout, cancellation and redirect scheduling.

### Verification

```powershell
go test -count=1 ./...
go vet ./...
```

Both checks passed. The fetcher suite verified the HTTP status, streaming size limit, redirects, timeout and cancellation. After correcting the redirect test source path (which the robots rule also blocked), the complete integration and configuration suites passed.

### CLI result display

Print a startup message and stream each JSON Lines result to the terminal while saving the identical records in `output/pages.jsonl` (or the configured output path).

### Next: Day 03

Extract HTML parsing into `internal/parser`, clarify URL normalization and link resolution, and test relative links, fragments, query strings, non-HTTP links and binary content.

## Day 03 — HTML parser (2026-12-23)

- Moved HTML parsing into `internal/parser` and integrated it with the crawler.
- Extracted the page title and anchor URLs using goquery.
- Resolved relative links, protocol-relative links and HTML base URLs; removed fragments while preserving query strings and escaped paths.
- Skipped non-HTTP(S) links, malformed URLs, embedded credentials and non-HTML responses.
- Reused URL normalization for seed URLs, redirects and extracted links. Default-port normalization and the concurrent visited set are planned for Day 05.
- Added parser tests for title extraction, URL resolution, query strings, fragments, invalid links, base elements and non-HTML content. Static HTML is supported; JavaScript is not executed.

### Verification

```powershell
go test -count=1 ./...
go vet ./...
```

Both checks passed, including the new parser tests and the existing crawler integration tests.

### Next: Day 04

Extract the worker pool into `internal/crawler`, use a bounded buffered jobs channel, retain goroutines and `sync.WaitGroup`, and verify that five workers handle 100 queued jobs with at most five concurrent requests.

## Day 04 - Bounded worker pool (2026-12-23)

- Extracted the worker pool into `internal/crawler` with a jobs channel buffered to the worker count.
- Start exactly N goroutines. Each worker processes a single job at a time, and `sync.WaitGroup` ensures the result channel closes after all workers exit.
- The scheduler owns URL deduplication, pending work and page limits. It drains results for every submitted job; canceled queued jobs return an error without starting another fetch.
- Added `TestWorkerLimit` with 100 unique local HTTP jobs, a five-request barrier and counters for worker starts, request peak and completed jobs.

### Verification

```powershell
go test -v -run TestWorkerLimit -count=1 ./internal/crawler
go test -count=1 ./...
go vet ./...
```

All three checks passed in the Windows checkout. `TestWorkerLimit` measured 5 worker starts, 100 completed jobs and a peak of 5 concurrent requests, with no requests left active at shutdown.

### Next: Day 05

Implement a mutex-protected visited URL set with atomic check-and-insert and default-port normalization.

## Day 05 - Mutex and URL deduplication (2026-12-23)

- Added a mutex-protected visited set in internal/visited.
- AddIfNew checks duplicates and reserves a page slot within the same critical section.
- Seeds, discovered links, and redirects all use the visited set before scheduling.
- Normalize host casing and default HTTP/HTTPS ports while preserving other ports, IPv6 brackets, paths, and query strings.
- Verified 100 concurrent attempts accepted one URL and rejected 99 duplicates. A separate concurrent test verified the page cap. All parser tests passed. The full project test suite (go test -count=1 ./...) and go vet ./... also passed.

### Next: Day 06

Verify the dynamic scheduler with cyclic links and large batches of discovered URLs without deadlocking the workers.

## Day 06 - Dynamic scheduler (2026-12-23)

- Verified the existing scheduler design using a local HTTP graph with one seed, 20 branch pages and 100 shared leaf pages. Each branch discovers a batch larger than the worker pool's jobs buffer, and links cycle back to previously discovered pages.
- Added `TestDynamicScheduler` to exercise five workers, duplicate seeds and links, finite graph exhaustion, the maximum page count and the maximum crawl depth.
- The test compares JSON Lines records against server request counts and requires each visited URL to have exactly one successful request and result. The crawl context has a 15-second deadline to catch scheduling stalls.

### Verification

```powershell
go test -v -run TestDynamicScheduler -count=1 -timeout 45s ./cmd/crawler
go test -count=1 -timeout 60s ./...
go vet ./...
```

All three checks passed. The cyclic graph completed all 121 unique pages, the page-limited crawl completed exactly 50 pages, and the depth-limited crawl completed 21 pages. Every requested page appeared once in the results.

## Day 07 - Breadth-first depth control (2026-12-23)

- Process crawl depths in order while fetching pages at each depth concurrently. A fast, longer route can no longer reserve a URL before a slower, shorter route reaches it.
- Collect deduplicated links for the next depth in a bounded pending queue. Reserve them only after all current-depth pages and redirects have completed.
- Keep redirects at their source depth and give them priority over discovered links at the next depth. The existing page cap still applies to all reserved URLs.
- Added `TestSchedulerUsesShortestDepth` with competing paths and a delayed redirect. It checks that a shared page is reached at depth 2, its child is visited at depth 3, and the redirected destination is reached at depth 1.

### Verification

```powershell
go test -v -run 'TestSchedulerUsesShortestDepth|TestDynamicScheduler' -count=1 -timeout 45s ./cmd/crawler
go test -count=1 -timeout 60s ./...
go vet ./...
```

All checks passed. The competing-path and delayed-redirect graph reached every expected URL at the correct depth, and the Day 06 graph still completed 121, 50 and 21 unique pages under its three configurations.

## Day 08 - Robots.txt handling (2026-12-24)

- Moved rules retrieval into `internal/robots`. Follow up to five same-origin redirects, resolve relative destinations and reject loops, credentials and changes of origin.
- Share one rules lookup per origin during a crawl. Workers waiting for one site's rules release the shared hosts lock so other sites can proceed.
- Allow pages when robots.txt returns 404. Block requests when the server denies access, rate limits the rules request, returns a server error or fails to respond.
- Added local HTTP tests for rule selection, redirect boundaries, HTTP errors, concurrent lookups and blocked pages.

### Verification

```powershell
go test -v -run 'TestRobotsPerOrigin|TestRules' -count=1 ./cmd/crawler ./internal/robots
go test -count=1 -timeout 60s ./...
go vet ./...
```

## Day 09 - Per-origin request spacing

- Initialize each origin's shared rate limiter after loading its robots.txt rules. Use the longer of the configured delay and the matching user agent's crawl delay.
- Keep the first page request immediate and limit subsequent starts across workers. A zero CLI delay still honors a site's crawl delay.
- Added local tests for agent-specific and wildcard groups, fractional delays, a longer CLI delay and a crawl deadline that prevents a second request.

### Verification

```powershell
go test -count=1 -timeout 60s ./...
go vet ./...
```

## Day 10 - Graceful shutdown

- Handle Ctrl+C as an interrupted crawl and report the saved result count after closing the output file. Report file close errors.
- Cancel the crawl on an output write failure, stop discovering links and return the original write error after draining submitted jobs.
- Added integration tests that cancel two active HTTP requests with buffered jobs and verify one cancellation result per submitted job. A separate test confirms output failure prevents discovered child requests.
- The full test suite (`go test -count=1 -timeout 60s ./...`), `go vet ./...` and the whitespace check passed.

## Day 11 - Retries and backoff

- Added `--retries`, defaulting to two extra attempts and accepting 0 through 10.
- Retry temporary network failures and HTTP 408, 429, 500, 502, 503 and 504. Use exponential backoff starting at one second, capped at 32 seconds, and honor longer Retry-After values in seconds or HTTP-date format.
- Apply the origin's rate limit before every page attempt. Robots.txt requests use the same retry policy. Preserve one final result per scheduled URL and cancel waits when the crawl stops.
- Added tests for recovery, exhausted and disabled retries, permanent HTTP errors, timeout recovery, Retry-After cancellation, configuration validation and recovery through the crawler entry point.
- Verification passed with `go test -count=1 -timeout 60s ./...`, `go vet ./...` and `git diff --check`.

## Day 12 - Output formats

- Added `--format jsonl|json|csv`, defaulting to JSON Lines. Default filenames follow the selected format, and explicit output paths are preserved.
- Added a streaming encoder in `internal/output`. JSON arrays finalize on normal completion and graceful cancellation. CSV writes headers, escapes quoted and multiline values and stores links as JSON.
- Continue displaying JSON Lines in the terminal. Report encoding and finalization failures through the existing shutdown flow.
- Added format round-trip tests, empty output and write failure checks, configuration tests and a crawl integration test for JSON output.
- Verification passed with `go test -count=1 -timeout 60s ./...`, `go vet ./...` and `git diff --check`.

## Day 13 - Crawl statistics

- Use the existing CrawlStats model to report fetched, failed, duplicate and robots-blocked URL counts, plus peak HTTP concurrency. Print the summary to stderr after results are finalized.
- Count final URL outcomes once, including successful redirects, cancellation and retries. Explicit robots rule denials are included in the failure count.
- Count duplicate eligible URLs in seeds, pending discoveries and redirects while distinguishing page-limit rejections.
- Measure concurrent HTTP attempts with atomic counters, including response body reads, robots lookups and retries.
- Added deterministic statistics checks for a graph with failures, duplicates and redirects, plus a page-limited crawl. Extended cancellation, retry recovery and concurrent worker tests to verify statistics.
- The full test suite (`go test -count=1 -timeout 60s ./...`), `go vet ./...` and `git diff --check` passed.

## Day 14 - End-to-end CLI verification

- Added an executable integration test using a local HTTP fixture with HTML metadata, duplicate links, robots exclusions, redirects and a missing page.
- Run the CLI with JSON Lines, JSON and CSV. Verify default and custom paths, valid file contents, terminal records, URL totals and crawl statistics.
- Check validation exit code 2 for unsupported formats, invalid worker counts and invalid seed URLs. Verify existing output files survive validation failures.
- Build the executable in a temporary directory and bound build and crawl times. The short test mode skips this executable integration check.
- Verification passed with `go test -count=1 -timeout 120s ./...`, `go vet ./...` and `git diff --check`.

## Day 15 - Crawl duration limit

- Added `--duration` for an optional whole-crawl deadline. The default of zero disables this limit; negative values fail configuration validation.
- Use the existing context cancellation flow to stop active requests and backoff waits, drain submitted jobs, finalize the output and print statistics.
- Report reaching the configured time limit as a successful bounded crawl. Output failures continue to return an error.
- Extended executable tests to verify interruption during an HTTP request and a long Retry-After wait. Both preserve a completed page, record the canceled job and finalize valid JSON.
- Verification passed with `go test -count=1 -timeout 120s ./...`, `go vet ./...` and `git diff --check`.

## Day 16 - Seed files

- Added repeatable `--seed-file` inputs that combine with `--url` and `--seeds` in flag order.
- Read one UTF-8 URL per line, trim surrounding whitespace and skip blank lines and full-line comments. Handle Windows line endings and a leading UTF-8 byte-order mark.
- Reuse seed validation and scheduler deduplication. Fail file loading and URL validation before opening the output file.
- Added tests for mixed inputs, multiple files, fragments and queries, missing and empty files, invalid URLs and scanner errors. The executable test now loads JSON-format crawl seeds from a file and verifies that a missing file preserves existing results.
- Verification passed with `go test -count=1 -timeout 120s ./...`, `go vet ./...` and `git diff --check`.

## Day 17 - Quiet terminal output

- Added `--quiet` to suppress per-URL records in the terminal while saving results to the configured output file.
- Keep startup messages, errors, crawl statistics and the saved result count visible on stderr.
- Extended executable tests for quiet mode with JSON Lines, JSON and CSV. Verify empty stdout, populated result files and final statistics.
- Verification passed with `go test -count=1 -timeout 120s ./...`, `go vet ./...` and `git diff --check`.

## Day 18 - URL path filters

- Added repeatable `--include` and `--exclude` regular expressions, compiled during configuration parsing. Match decoded URL paths with exclusion precedence and any-match include selection.
- Apply filters to seeds, discovered links and redirect destinations before reserving page slots. Keep robots.txt rule retrieval enabled.
- Skip filtered seeds and links. Record a source error for an excluded page redirect. An entirely filtered seed list completes with empty results.
- Added unit tests for path matching, decoded escapes, query strings, fragments, case sensitivity, defaults and invalid expressions. Extended executable tests for repeated flags, seed and link filtering, redirects, page caps, empty crawls and validation preserving existing files.
- Verification passed with `go test -count=1 -timeout 120s ./...`, `go vet ./...` and `git diff --check`.

## Day 19 - Automated CI checks

- Added `.github/workflows/ci.yml` for pushes and pull requests with Linux and Windows jobs.
- Install the Go version from `go.mod` using the setup-go action. Run the full test suite, including the executable CLI test, and `go vet`.
- Limit each job to ten minutes and let both operating systems report their results independently. Use read access to repository contents.
- GitHub-hosted verification becomes available once the workflow is pushed.
- Validated the YAML structure, triggers, operating-system matrix, Go version input and check commands locally. The test retry failed when the CLI integration test's executable build exceeded its one-minute deadline. Other package tests passed. The stalled original test and vet commands were stopped, so full local verification remains incomplete.

## Day 20 - Downloadable binary packages

- Added `scripts/package.py` to build Windows, Linux and macOS executables for amd64 and arm64, with CGO disabled. Package the executable and README in ZIP or tar.gz format and write a SHA-256 checksum alongside each archive.
- Added `.github/workflows/packages.yml` for manual runs and `v*` tags. Gate six build targets on tests and vet, then upload each package as a downloadable workflow artifact.
- Documented artifact downloads, extracted executable usage and local cross-compilation.
- GitHub-hosted package builds become available once the workflow is pushed.
- Verified all six local cross-builds, archive contents, binary architectures and SHA-256 checksum files. Verified executable permissions in Unix archives and ran the Windows amd64 executable with `--help`.
- Validated Python syntax, the workflow structure and matrix, and `git diff --check`. Initial sandboxed builds encountered module-cache permission errors and were successfully rerun with normal cache access. GitHub-hosted tests and artifact upload remain pending the first workflow run.

## Day 21 - Version and build metadata

- Added `--version` to print the release label, commit, UTC build time, platform and Go version without seed URLs or output file creation.
- Embed metadata through Go linker flags in the packaging script. Mark local source edits with a dirty commit suffix and validate user-provided release labels.
- Pass version tags into the packaging workflow through an environment variable. Source builds and branch packages default to `dev`.
- Added configuration and executable tests for version output, injected linker metadata and preservation of existing output files.
- Full tests (`go test -count=1 -timeout 120s ./...`) and `go vet ./...` passed. Validated packaging syntax and workflow metadata configuration, built a Windows amd64 package with a test release label and verified its version output and checksum. Invalid package labels were rejected before output creation.

## Day 22 - HTTP request metrics

- Added per-URL `attempts` and `fetch_time_ms` values across JSON Lines, JSON and CSV. Append the two CSV columns after the existing eight fields.
- Measure HTTP attempt duration through response body closure and accumulate time and attempts across retries. Preserve completed-attempt metrics when cancellation interrupts backoff or rate limiting.
- Report zero metrics for pages blocked before their first HTTP attempt. Page request metrics count the page's HTTP operations; robots lookups and scheduler waits occur outside the measured interval.
- Extended fetcher tests for retry accumulation, timeouts, canceled backoff, unstarted requests and delayed response bodies. Extended round-trip and executable tests to verify metric consistency across formats.
- Full tests (`go test -count=1 -timeout 120s ./...`), `go vet ./...` and `git diff --check` passed. Corrected the fast-request checks to allow zero measurements and increased the version smoke test's startup allowance to thirty seconds after a local startup timeout.

## Day 23 - Concurrency and coverage checks

- Run Linux CI tests with the race detector and collect atomic coverage on Linux and Windows. Print coverage summaries and upload a separate report artifact per runner.
- Added a deterministic worker-pool cancellation test with two active fetches and 100 submitted jobs. Require exactly one canceled result per job and a closed result channel after both workers exit.
- Quote coverage file flags for PowerShell compatibility and ignore the generated root coverage profile.
- Documented local race checks and coverage reporting. GitHub-hosted runner execution remains pending a push of the workflow changes.
- The full local Windows race and atomic-coverage suite passed with 82.8% overall statement coverage and no detected races. `go vet ./...`, workflow YAML validation and `git diff --check` passed. Generated an HTML coverage report at `output/coverage.html`.

## Day 24 - Sitemap discovery, custom headers, and cookies

- Added repeatable `--header` (`Name: Value`) and `--cookie` (`name=value`) flags with validation in `internal/config` and request application in `internal/fetcher`.
- Added `internal/sitemap` and `--sitemap` to discover additional depth-0 seed URLs from `robots.txt` `Sitemap:` directives or `<origin>/sitemap.xml`, supporting `<urlset>`, `<sitemapindex>` recursion, and gzipped XML sitemaps while respecting host scope, URL filters, and `max-pages`.
- Refactored `cmd/crawler` to route `run` and `runWithStats` through `runConfig` and added unit and integration tests for headers, cookies, and sitemap discovery.

## Day 25 - Host scope and crawl checkpointing

- Added `--scope` (`host`, `subdomains`, `any`) to support subdomain and cross-host crawling while retaining per-origin `robots.txt` and rate limiting.
- Added `internal/checkpoint` and `--checkpoint` / `--resume` flags to atomically persist and restore crawl frontier state (`SeedHosts`, `Completed`, `Queue`, `NextDepth`, `Stats`) across interruptions.
- Added `visited.Set.Mark` and unit/integration tests for scope matching, cross-host crawling, and mid-crawl interruption and resume.
