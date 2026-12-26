# ddx

CLI for the [Datadog](https://www.datadoghq.com/) API. 36 command groups covering logs, metrics, traces, monitors, incidents, error tracking, RUM, APM, **continuous profiler**, usage/cost billing, feature flags, notebooks, and more — with SQL-style log analysis (HAVING, DATE_TRUNC, multiple aggregates), multi-metric formulas and scalar queries, custom-metric cardinality cost control, APM latency percentiles (p50/p75/p99) and full trace waterfalls, profiler flame-graph aggregation, and parallel health snapshots. Pairs with the [Datadog MCP server](https://docs.datadoghq.com/bits_ai/mcp_server/) for log SQL JOINs — RUM aggregation and trace waterfalls are native now.

## Install

**Prebuilt binary** (Linux and macOS, amd64 and arm64) from the [latest release](https://github.com/nicolasacchi/ddx/releases/latest):

```bash
# pick your platform: linux_amd64, linux_arm64, darwin_amd64, darwin_arm64
V=$(curl -fsSL https://api.github.com/repos/nicolasacchi/ddx/releases/latest | grep -o '"tag_name": *"[^"]*"' | cut -d'"' -f4)
curl -fsSL "https://github.com/nicolasacchi/ddx/releases/download/${V}/ddx_${V#v}_darwin_arm64.tar.gz" | tar -xz ddx
sudo mv ddx /usr/local/bin/
```

**With Go** (1.27+):

```bash
go install github.com/nicolasacchi/ddx/cmd/ddx@latest
```

**From source**:

```bash
git clone https://github.com/nicolasacchi/ddx.git
cd ddx
make install   # → ~/go/bin/ddx
```

`ddx --version` reports the version on all three paths (the release tag for a binary or `go install`, `git describe` for a source build).

## Quick Start

```bash
# Configure credentials
export DD_API_KEY=your-api-key
export DD_APP_KEY=your-app-key
export DD_SITE=datadoghq.eu    # or datadoghq.com

# Or use config file
ddx config add production --api-key KEY --app-key KEY --site datadoghq.eu

# Search error logs
ddx logs search --query "status:error" --from 1h

# SQL-style log analysis
ddx logs sql "SELECT service, COUNT(*) FROM logs WHERE status = 'error' GROUP BY service LIMIT 10" --from 1h

# List alerting monitors
ddx monitors search --query "status:alert"

# Multi-metric query with formulas
ddx metrics query --queries "avg:system.cpu.user{*}" --from 4h

# Error tracking
ddx error-tracking issues search --from 1d

# Full trace waterfall (indented span tree)
ddx traces waterfall <trace-id>

# Current-month estimated Datadog bill
ddx usage estimated

# Health snapshot (parallel fetch)
ddx overview --from 1h
```

## Authentication

Credential resolution order (per field, first non-empty wins):

1. `--api-key` / `--app-key` / `--site` flags
2. The project named by an explicit `--project` flag
3. `DD_API_KEY` / `DD_APP_KEY` / `DD_SITE` environment variables
4. The `default_project` in `~/.config/ddx/config.toml` (only when no API key came from a flag or the environment)

An explicit `--project` beats the environment, so `--project staging` never silently runs against production keys exported in your shell. An unknown `--project`, an unknown `default_project` and a malformed config file are reported as errors.

### Multi-Project Config

```toml
default_project = "production"

[projects.production]
api_key = "your-api-key"
app_key = "your-app-key"
site = "datadoghq.eu"

[projects.staging]
api_key = "staging-key"
app_key = "staging-app-key"
site = "datadoghq.eu"
```

Switch projects: `ddx --project staging monitors list`

### Required App Key Scopes

`logs_read_data`, `metrics_read`, `monitors_read`, `dashboards_read`, `incidents_read`, `rum_read`, `hosts_read`, `timeseries_query`, `rum_apps_read` (for `pa`), `feature_flag_config_read` and `feature_flag_environment_config_read` (for `flags`)

## Global Flags

| Flag | Short | Default | Description |
|------|-------|---------|-------------|
| `--api-key` | | | Datadog API key |
| `--app-key` | | | Datadog App key |
| `--site` | | `datadoghq.eu` | Datadog site |
| `--project` | | | Named project from config |
| `--json` | | false | Force JSON output |
| `--jq` | | | gjson path filter |
| `--from` | | `1h` | Time range start: look-back (`1h`, `7d`, `1h30m`), `now-2h`, RFC3339, UTC date (`2026-03-19`, `2026-03-19T09`, `2026-03-19 09:00`) or epoch seconds/ms |
| `--to` | | `now` | Time range end (same forms, plus `now+1h`); must be after `--from` |
| `--limit` | | 50 | Max results. Lists of things (monitors, hosts, incidents, teams, users, cases, services, ...) read as many pages as needed and say on stderr when the limit cut them; 0 = all. Only a non-zero limit on `hosts list` and `incidents list` reads one page (at most 1,000 and 100 rows): use 0 or `--all` for more. The event searches read one page: up to 5,000 rows, 1,000 for `cicd` and with 0. `usage`, `cost` and `flags` print every row unless you pass it |
| `--verbose` | `-v` | false | Print request/response to stderr |
| `--quiet` | `-q` | false | Suppress informational notes on stderr (counts, tips, "more results exist", the agent-mode row-cap note). Warnings and notes about an incomplete multi-request result still print |
| `--dry-run` | | false | No command sends a state-changing request; the mutation is printed and ddx exits 0 (reads still run) |

## Output

- **TTY** (interactive terminal): human-readable tables
- **Piped** (non-TTY): JSON automatically
- **`--json`**: force JSON in any context
- **`--jq`**: gjson filter (uses [gjson syntax](https://github.com/tidwall/gjson), NOT jq)

If a `--jq` filter comes back empty against non-empty data (a likely syntax mistake, not an intentionally-empty result), ddx prints a short gjson path cheat-sheet to stderr once per invocation — never to stdout, so it never pollutes JSON/table output.

Search commands (`logs search`, `rum events`, `traces search`, `events search`) are capped by `--limit`, and the API does not always return a total. When a page comes back full and the API reports more results (`meta.page.after`), ddx prints `<cmd>: showing N, more results exist; raise --limit or use "<cmd> aggregate" for counts` on stderr (the `aggregate` hint only where that command exists); at 5,000 rows, the most one call returns, it says to narrow the search or the time range. A `N total results` line appears only when the API supplies a total.

Examples:
```bash
ddx monitors list                              # Table in terminal
ddx monitors list --json                       # Force JSON
ddx monitors list | jq .                       # Auto-JSON when piped
ddx monitors list --jq '#.{id:id,name:name}'   # gjson filter
```

## Wrong Calls

An unknown command or flag exits 1, and the error says what to run instead when ddx knows it: `spans` points to `traces` and `apm`, a flag that only the `search` command of the same group has names that command, and a flag that arrives in one word with its value (`${VAR:+--group-by "$VAR"}` in zsh) shows the form that works, `${VAR:+--group-by=$VAR}`.

Accepted spellings: `slo` for `slos`, `feature-flags` for `flags`, `metrics search` for `metrics list`, `logs sql --query "SELECT ..."` for `logs sql "SELECT ..."`. `metrics list` takes no argument: filter names with `--query`.

## Exit Codes

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1 | API or network error |
| 2 | Authentication error (401/403) |
| 3 | Validation (400, 409, 422, a blank selector in a write command, or arguments ddx knows the API rejects: flags such as `--extra-fields`, a `--limit` too high for several `--group-by` fields) |
| 4 | Not found (404) |
| 5 | Rate limited (429) |
| 6 | Write refused, confirmation required (re-run with `--yes`) |

**Blank values.** In a write command a flag that selects what is affected exits 3 when it is given but blank, or has a blank element. For `downtimes create --monitor-tags "$TAGS"`, `--end`, and `--query` of log and RUM metrics, archives, destinations and retention filters, the API would read a blank value as "everything" or "for ever": leave the flag out to mean that. The tag lists of `metrics tags set` and `metrics tag-rules` cannot be set to empty with ddx. A blank `--project` or `--site` exits 3 in every command.

## Commands

### `logs` — Log Search & Analysis

```bash
ddx logs search --query "status:error" --from 1h
ddx logs search --query "service:web kube_namespace:prod" --from 4h --limit 20
ddx logs aggregate --query "status:error" --compute "count" --group-by "service" --from 1h
ddx logs aggregate --query "service:web" --compute "avg(@duration)" --group-by "@http.status_code" --from 4h
ddx logs aggregate --query "service:web" --compute "pc95(@duration)" --group-by "service,status" --from 1h  # one bucket per pair
ddx logs sql "SELECT service, COUNT(*) FROM logs WHERE status = 'error' GROUP BY service LIMIT 10" --from 1h
ddx logs sql "SELECT @http.status_code, AVG(@duration) FROM logs GROUP BY @http.status_code" --from 4h
```

`logs aggregate` and `rum aggregate` take a comma list and a repeated flag alike: `--group-by "a,b"` = `--group-by a --group-by b`. `--limit` applies to each field, and the API allows 10,000 groups in total: with several fields a default limit (or 0) is lowered to fit, with a note on stderr, and an explicit one that is too high is a validation error (exit 3). `--compute` also takes percentiles (`pc75`, `pc90`, `pc95`, `pc98`, `pc99`), `median` and `cardinality`. For several aggregates in one call use `logs sql`.

**Order.** Groups come highest `--compute` value first, so `--limit 10` is the top 10. `--sort value` gives the lowest first, `--sort name` / `-name` sort by name (versions up to v0.3.4 always kept the last names in alphabetical order, whatever their value). With several fields each level is ranked on its own: the top values of the first field and, inside each of them, the top values of the second. When sorting by value the API returns no `meta.page.after` cursor, so a result with as many groups as the limit may be partial: a stderr note says so (not with `-q`), raise `--limit` to check. The same holds for `logs sql` (`LIMIT`) and for `apm endpoints` (most requests first) and `apm errors` and `stats` (most spans first).

`logs search --extra-fields`, `logs search --patterns` and `logs sql --extra-columns` were removed: the API has no such parameters (it answered HTTP 400), and passing them now exits 3 with a hint. The same goes for flags that never had an effect: `metrics query --raw`, `services list --detailed`, `dashboards search --include-vars`, `incidents get --timeline-from` / `--timeline-to`. Each log already carries its custom attributes under `attributes.attributes`.

The `sql` command parses SQL and translates it to the Datadog aggregate API. Supports `COUNT`, `AVG`, `SUM`, `MIN`, `MAX` (several per query), `WHERE`, `GROUP BY`, `HAVING`, `ORDER BY`, `LIMIT`, `IN`, `DATE_TRUNC`. Not supported: `JOIN`, `UNION`, subqueries, CTEs, window functions. Groups come highest first by the first aggregate; `ORDER BY` takes one key: an aggregate, a `GROUP BY` field, or the alias or position of a `SELECT` column, `DESC` unless `ASC` is given. `LIMIT` applies to each `GROUP BY` field (10 when omitted). A query with a part that is not understood (`NULLS LAST`, an expression as the key, a table alias, `OFFSET`) exits 3 and is not sent, as does any other SQL parse error.

**Log cost-control config** (log-based metrics, archives, custom destinations — the levers for turning expensive indexed-log queries into cheap metrics or routing logs elsewhere):

```bash
ddx logs metrics list
ddx logs metrics create --name logs.bot.count --query "@user_agent.type:crawler" --compute count --yes
ddx logs archives list
ddx logs archives create --name "Nginx Archive" --query "source:nginx" \
  --destination-json '{"type":"s3","bucket":"my-bucket","integration":{"account_id":"123456789012","role_name":"my-role"}}' --yes
ddx logs archives update ARCHIVE_ID --name "Nginx Archive" --query "source:nginx env:prod" \
  --destination-json '{"type":"s3","bucket":"my-bucket","integration":{"account_id":"123456789012","role_name":"my-role"}}' --yes   # attributes not given are kept
ddx logs destinations list
ddx logs destinations create --name "Nginx logs" --query "source:nginx" \
  --forwarder-json '{"type":"http","endpoint":"https://example.com","auth":{"type":"basic","username":"u","password":"p"}}' --yes
```

### `monitors` — Monitor Management

```bash
ddx monitors list                                    # All monitors
ddx monitors list --status alert                     # Filter by status
ddx monitors get 12345678                            # Single monitor
ddx monitors search --query "status:alert"           # Rich search
ddx monitors search --query "notification:slack-ops" # By notification channel
ddx monitors mute 12345678 --yes                     # Mute
ddx monitors unmute 12345678                         # Unmute
```

### `metrics` — Metric Queries, Scalar, & Cardinality Control

```bash
ddx metrics query --queries "avg:system.cpu.user{*}" --from 1h
ddx metrics query --queries "avg:cpu{*}","avg:mem{*}" --formulas "query0 + query1" --from 4h
ddx metrics query --queries "avg:trace.hits{*}" --formulas 'anomalies(query0, "basic", 2)' --from 24h
ddx metrics query --metric system.cpu.user --from 1h                       # shortcut for avg:system.cpu.user{*}
ddx metrics query --queries "avg:system.cpu.user{*}" --interval 1h --from 24h  # duration-string interval, not just millis
ddx metrics query --queries "sum:system.disk.used{*}" --strict-types       # error (not just warn) on sum: over a gauge
ddx metrics list --name-filter "system.cpu"                                 # names containing the text, ignoring case
ddx metrics list --name-filter "system.*.idle" --limit 0                   # * is a wildcard; --limit 0 = all
ddx metrics metadata system.cpu.user
ddx metrics query --queries "avg:system.cpu.user{*}" --summary               # min/max/avg and the points; intervals without data are left out
ddx metrics context system.cpu.user --include-assets                       # --include-tags=false: tag names without values
ddx metrics submit --metric custom.gauge --value 42 --tags "env:prod" --yes

# Scalar queries — one aggregated number per group (Query Value/Table/Toplist widgets)
ddx metrics scalar --queries "avg:system.cpu.user{*} by {env}" --from 1h
ddx metrics scalar --queries "sum:trace.web.request.hits{*}","sum:trace.web.request.errors{*}" \
  --formulas "query1 / query0" --reducer sum --from 4h

# Custom-metric cardinality cost control
ddx metrics volumes system.cpu.user --window 7200                          # hourly avg cardinality / point volume
ddx metrics estimate dist.request.latency --groups app,host --pct          # estimated output-series count
ddx metrics tag-cardinalities system.cpu.user                              # per-tag cardinality deltas
ddx metrics tags get http.endpoint.request                                 # current tag configuration
ddx metrics tags set http.endpoint.request --metric-type distribution --tags app,datacenter --yes
ddx metrics tag-rules list                                                 # org-wide tag indexing rules
ddx metrics tag-rules create --name my-rule --metric-name-matches "dd.test.*" --tags env,service --yes
```

`--queries`/`--formulas` are repeatable flags (`--queries "avg:a{*}" --queries "avg:b{*}"`); a single value may also comma-join multiple queries — the split happens outside `{}`/`()`/quotes, so `avg:a{x:1,y:2},avg:b{*}` still works as one `--queries` value. `metrics query --query` is an alias of `--queries`.

When a query comes back empty, `metrics query` and `metrics scalar` look up the metric and say on stderr whether it does not exist (`warning: Datadog has no metric named "x"`, also with `-q`) or exists without data in that window. The output and the exit code stay the same. A formula that has a value gets no such note, and Datadog can count a metric that does not exist as 0 there: `query0 / query1` is 0 when `query0` is mistyped.

`metrics list --name-filter` (alias `--query`) reads the complete list, following the API's cursor, and applies `--limit` to the matches. Without a name filter it stops at `--limit` and says on stderr that more exist. The list has the metrics that reported in the last 24 hours; `--from` (at most 60 days ago) changes that, and it always runs until now.

### `incidents` — Incident Management

```bash
ddx incidents list                                           # Active incidents (first page)
ddx incidents list --all                                     # Every page (page[offset]/page[size], capped 20 pages); an explicit --limit still cuts
ddx incidents list --query "state:active severity:SEV-1"     # Filtered
ddx incidents get INCIDENT_ID --timeline                     # With timeline
ddx incidents facets --query "state:active"                  # Faceted counts
ddx incidents create --title "Checkout errors spiking" --severity SEV-2 --yes
ddx incidents update 45 --severity SEV-3 --summary "..." --yes  # Patch fields
ddx incidents resolve 45 --root-cause-file ./rca.md --yes    # state=resolved, resolved=now
```

`update` and `resolve` accept either the public id (`45`) or the UUID. When the public id is passed, ddx does a `GET /api/v2/incidents/{id}` first to resolve the UUID the PATCH endpoint requires.

`create` **never sets `fields.slug`/`public_id`** — Datadog assigns the incident number on creation, printed after the call. `IR-` numbers belong to Datadog, never invented locally.

### `error-tracking` — Error Tracking

```bash
ddx error-tracking issues search --from 1d
ddx error-tracking issues search --query "service:web" --persona backend --from 7d
ddx error-tracking issues search --persona all --from 1d     # fan out backend+frontend+mobile, merge results
ddx error-tracking issues get ISSUE_UUID
ddx error-tracking issues set-state ISSUE_UUID --state RESOLVED --yes
ddx error-tracking issues assign ISSUE_UUID --assignee user@example.com --yes
```

### `dashboards` — Dashboard Discovery

```bash
ddx dashboards list
ddx dashboards get DASHBOARD_ID
ddx dashboards search --query "backend" --sort -modified_at   # title, created_at, modified_at; - = descending
```

### `rum` — Real User Monitoring

```bash
ddx rum apps                                                          # List apps
ddx rum events --query "@type:error" --from 1h                        # Error events
ddx rum events --query "@type:view @view.loading_time:>5000" --from 24h  # Slow pages
ddx rum sessions --from 1h
ddx rum aggregate --query "@type:error" --compute "count" --group-by "@view.url" --from 1h  # server-side grouping
ddx rum aggregate --query "@type:error" --group-by "@session.type,@browser.name" --from 1h  # one bucket per pair

# Retention filters (which RUM events are actually stored, scoped per --app)
ddx rum retention-filters list --app APP_ID
ddx rum retention-filters create --app APP_ID --name "Errors only" --event-type error --sample-rate 100 --yes

# RUM-based metrics (api/v2/rum/config/metrics); session and view need --uniqueness-when match or end
ddx rum metrics list
ddx rum metrics create --id rum.sessions.web.count --event-type session --compute count --uniqueness-when match --yes
```

### `pa` — Product Analytics (unsampled events)

The Product Analytics analytics API reads the **unsampled** event store (15-month retention, raw event grain) — unlike `rum events`, which only sees the events kept by the RUM retention filters. Alias: `product-analytics`. Needs the `rum_apps_read` scope.

```bash
ddx pa list --query "@type:action" --columns @action.name,@session.id --from 1d --format csv --out actions.csv
ddx pa list --query "@type:action" --columns @action.name --from 2h --format jsonl | jq -r '."@action.name"'
ddx pa scalar --query "@type:action" --compute count --group-by @type --from 7d
ddx pa scalar --query "@type:view" --compute "cardinality(@session.id)" --group-by "@view.name:50" --format csv
ddx pa timeseries --query "@type:view" --compute "cardinality(@session.id)" --interval 1d --from 14d
```

- `pa list` — raw rows, keyset-paged and streamed (`--format json|jsonl|csv`, `--sort asc|desc`, `--page-size` ≤1000, `--max-rows`, `--out FILE`). Ends with `rows fetched` vs the API `total_count` on stderr. Under `CLAUDECODE` stdout is capped at 100 rows (stated on stderr) unless `--max-rows N|0` or `--out` is given.
- `pa scalar` / `pa timeseries` — `--compute count|cardinality(@f)|sum(@f)|avg(@f)|min(@f)|max(@f)`, repeatable `--group-by "@facet[:limit]"` (limit default 20; a stderr note, even with `--quiet`, says when a facet hit its limit), `--interval` for timeseries (the API's trailing bucket at/after `--to` is dropped); tidy rows (`time`, `time_ms`, group facets, `value`).
- `--data-source product_analytics|product_analytics_occurrence`, `--format json|csv`.
- **Shared rate limit**: 60 requests/min per user across *every* process using the same keys. ddx paces all `pa` calls through a cross-process limiter (flock state under `$XDG_STATE_HOME/ddx/ratelimit/`, one bucket per site+app key, default 1 call/s; `--min-interval` (0 disables spacing) or `DDX_PA_MIN_INTERVAL`; if the state dir is unwritable ddx warns once and falls back to an in-process limiter), so parallel agents stay under the limit together, honours `x-ratelimit-*` headers, retries 429/5xx, and prints a stderr note when waiting >2s (`--quiet` hides it).
- **Safety**: waits and server blocks (`x-ratelimit-remaining: 0`, 429) are shared with processes already sleeping on a slot; persisted blocks are capped at 2 min (clock jumps / bogus headers can't wedge the bucket). A plain HTTP 500 gets 3 attempts in total (body shown in the error); 502/503/504/network up to 8 attempts in total. Ctrl-C/SIGTERM close the output cleanly and report `INCOMPLETE`; a mid-stream `pa list` failure is reported on stderr only, so stdout stays a valid document. The rows-vs-`total_count` mismatch note is printed even with `--quiet`. On Windows the limiter is in-process only (no cross-process guarantee).
- **Caveats**: windows shorter than one whole second (or `from >= to`) are rejected; the API floors the window edges to whole seconds, so rows in the partial last second before `--to` can be dropped, and a sub-second `--from` is floored and can add rows up to 999 ms before it; columns that do not distinguish events make `rows` mean distinct records under those columns; `--from/--to` are floored to whole seconds by the API (sub-second windows error); a full page inside a single second cannot be paged and fails loudly; the API caches responses by query shape + minute-rounded window, so ddx appends a harmless `-@ddx_nonce:<hex>` term to every query (`--cache-bust=false` to disable).

### `traces` — APM Traces & Spans

```bash
ddx traces search --query "service:web status:error" --from 1h
ddx traces search --query "service:web" --from 15m --custom-attrs "http.*,peer.hostname"   # keep only matching attributes.custom paths
ddx traces get TRACE_ID                                              # the 200 newest spans, with a warning when there may be more and a note when none is indexed
ddx traces get TRACE_ID --service-entry-only                         # services and their number of indexed spans, counted by Datadog
ddx traces get TRACE_ID --include-path service:web                   # spans with this value, among the 20,000 newest
ddx traces get TRACE_ID --include-path @http.method:GET              # the same for a custom attribute (dotted path)
ddx traces list --service web --from 1h
ddx traces waterfall TRACE_ID                                         # full span tree, indented on TTY
ddx traces waterfall TRACE_ID --json                                  # nested {span, children} tree
ddx traces waterfall TRACE_ID --limit 20                              # cap rendered spans, truncation noted on stderr (not with -q)
```

`waterfall` fetches the trace in one call and reconstructs the parent/child tree client-side (native now — no longer requires the Datadog MCP server). Datadog can leave out spans of a very large trace without saying so: compare with `traces get --service-entry-only`, which counts the spans indexed in the last 48 hours.

### `apm` — Service Stats

```bash
ddx apm endpoints --service web               # endpoints that receive requests: count and latency
ddx apm endpoints --service web --all-spans   # every span: also outgoing calls, cache, queries, jobs
ddx apm stats --service web                   # the same count and latency per resource, always over every span
ddx apm errors --service web                  # error spans per resource, over every span
ddx apm dependencies --service web            # upstream and downstream services
```

`--env` defaults to `production`. `endpoints` keeps the spans with `@span.kind:server` (up to v0.4.1 it counted every span, so its top was cache commands and jobs). In `endpoints` and `stats`, `compute` has `c0` = count and `c1`-`c4` = average, p50, p75, p99 duration in nanoseconds. Only indexed spans count, and Datadog's [default sample](https://docs.datadoghq.com/tracing/trace_pipeline/trace_retention/#diversity-sampling) of them favors slow requests, errors and rare endpoints: counts are lower than the real traffic, and order and latency can differ from it. `endpoints` recalls this on stderr, and explains an empty answer there (neither with `-q`). The real number of requests is in the trace metrics, named after the operation of your framework:

```bash
ddx metrics scalar --reducer sum --queries "top(sum:trace.rack.request.hits{service:web,env:production} by {resource_name}.as_count(), 10, 'sum', 'desc')"
```

### `profile` — Continuous Profiler

```bash
# List individual profile uploads (id, pod, version, size, duration)
ddx profile list --service web --query "kube_deployment:web-canary" --from 1h --limit 20

# Top-N endpoints by metric — the headline view
ddx profile aggregate --service web --query "kube_deployment:web-canary" \
  --type alloc-samples --by endpoint --top 20 --from 7d

# Top-N hot functions (flame graph leaves) — drills past endpoint into call sites
ddx profile aggregate --service web --type cpu-time --by function --top 30 --from 1h

# Window totals across all profile types (cpu, alloc, heap, wall)
ddx profile summary --service web --from 1h

# Per-endpoint delta between two image versions — regression hunting
ddx profile diff --service web --type alloc-samples \
  --before-version v1.4.0 --after-version v1.5.0 --from 2d --top 20

# Per-endpoint delta between two arbitrary scopes — pod-vs-pod, canary-vs-prod, etc.
ddx profile diff --service web --type alloc-samples \
  --before-query "kube_deployment:web-canary" \
  --after-query  "kube_deployment:worker" --from 1h --top 10

# Per-function delta instead of per-endpoint — joined by (function, file), frame indices aren't stable across calls
ddx profile diff --service web --type alloc-samples --by function \
  --before-version v1.4.0 --after-version v1.5.0 --from 2d --top 30

# Single-profile drill-down — pick a profile from `list`, drill in for full metadata
# (profileStart/End, host, all tags, Ruby GC stats: heap_live_slots, minor/major_gc_count,
# total_allocated_objects, allocation sampling stats, profiler settings)
ddx profile get --event-id "<id from list>" --profile-id "<profile-id from list>" --by info

# Per-profile flame leaves (what's hot in this specific 60s sample?)
ddx profile get --event-id E --profile-id P --by function --type cpu-time --top 20
```

Hits `POST /profiling/api/v1/aggregate` (the same endpoint the Datadog UI uses to render the flame graph) and `POST /api/unstable/profiles/list`. Returns server-aggregated JSON — no raw pprof download needed.

**Valid `--type` values** (Ruby): `cpu-time`, `wall-time`, `alloc-samples`, `heap-live-samples`, `heap-live-size`. Note: `alloc-bytes` is **not** supported by the Ruby profiler — it emits allocation count, not byte size. The CLI catches this pre-flight with a clear error.

**`--limit`** sets how many profile uploads the API aggregates server-side (default 50). More profiles → more representative aggregation but slower response. `--top` is independent and trims the displayed results.

**Known limitations**: the Datadog Profiler API does NOT support endpoint-scoped flame graphs (`--by function` is always cross-endpoint; verified against the UI which has the same limitation). Heap-live samples have no endpoint attribution in Ruby — `--type heap-live-samples --by endpoint` returns 100 % `_UNASSIGNED_` and the CLI emits a stderr hint suggesting `--by function` instead. `diff` pre-flight rejects `--query "@endpoint:..."` (not a real filter tag — silently matches nothing) and warns on stderr when `profiles_in_window` is 0 on either side (comparison may be unrepresentative).

**Operational note**: when continuous profiling is not enabled, windows report `profiles_in_window: 0`; `aggregate`/`get` short-circuit that case and print `note: 0 profiles in window — nothing to aggregate (is continuous profiling enabled?)` on stderr instead of erroring on an empty decode.

### `flags` — Feature Flags (read-only)

```bash
ddx flags list                              # key, type, variants, on/off per environment
ddx flags list --search checkout            # name, key or tag contains the text
ddx flags get new-checkout                  # by key or id: rules and split per environment, last change
ddx flags history new-checkout              # newest first; without a flag, every flag of the organization
ddx flags history --from 7d
```

`list` leaves archived flags out unless `--include-archived`; `history` reads everything unless `--from`/`--to` are given. Both print every row; only an explicit `--limit` cuts them, and says so. `feature-flags` is an alias of `flags`. ddx never changes a flag.

### `services` — Service Catalog & Dependencies

```bash
ddx services list
ddx services get web
ddx services deps web --direction downstream
ddx services deps web --direction upstream --mermaid
ddx services team backend                    # definitions whose owner is the team; [] and a note for an unknown one
```

### `scorecards`, `investigations`, `network` — Service Health & Network Visibility

```bash
ddx scorecards list --name Observability
ddx scorecards rules --enabled-only --custom-only
ddx investigations list --monitor-id 12345678             # Bits AI investigations (preview/x-unstable API)
ddx network devices
ddx network connections --group-by client_service,server_service --from 4h
ddx network dns --query "client_service:checkout" --from 1h
```

All three were repointed off dead 404 endpoints this release (`api/v2/scorecards*` → `api/v2/scorecard/*`, `api/v2/security_monitoring/investigations` → `api/v2/bits-ai/investigations`, `api/v2/network/flows` → the two real Cloud Network Monitoring aggregate endpoints, replacing the removed `network flows`). `network connections`/`network dns` need **Cloud Network Monitoring enabled on the org** — without it Datadog returns a bare 400 (not 403) even for an otherwise valid request.

### `notebooks` — Notebook Management

```bash
ddx notebooks list
ddx notebooks get 12345
ddx notebooks search --query "investigation"
ddx notebooks create --name "CPU Investigation" --cells '[{"type":"markdown","data":"# Summary"}]' --type investigation
ddx notebooks create --name "Report" --cells @cells.json --type report   # cells from a file (@- = stdin)
ddx notebooks edit 12345 --cells '[...]' --append   # keeps existing cells
ddx notebooks edit 12345 --cells '[...]' --yes      # REPLACES all cells (needs --yes)
ddx notebooks delete 12345 --yes
```

Cells of `create` are `{"type","data","title"}`: `markdown` (text, no title), `metric` (a metric query) and `logs` (a log search, graphed as a count). Another type or key exits 3. `edit` takes cells in the format of the API, reads the notebook first and keeps its name, time, status, metadata and template variables. Tags and dropdown templates are not in the update schema of the API: if they are gone after the change, a warning prints the values they had.

### `hosts` — Infrastructure

```bash
ddx hosts list
ddx hosts list --filter "prod"
ddx hosts list --all                    # loop start/count pagination until total_matching is reached (capped 20 pages); sorted by name
ddx hosts query --tag "env:production" --group-by instance-type   # counts over every matching host
ddx hosts query --tag "env:production" --sort -cpu                 # name (default), aws_id, aws_name, up, apps, cpu, iowait, load
```

### `slos` — Service Level Objectives

```bash
ddx slos list
ddx slos get SLO_ID
ddx slos history SLO_ID --from 7d
```

### `downtimes` — Maintenance Windows

```bash
ddx downtimes list
ddx downtimes get DOWNTIME_ID
ddx downtimes cancel DOWNTIME_ID --yes
ddx downtimes create --scope "env:prod" --monitor-tags "service:checkout" --message "Deploy window" --yes
ddx downtimes create --scope "env:staging" --monitor-id 123 --start now --end 2h --yes
```

`create` schedules a **one-time** downtime only (no recurrence modeling). Omit `--start`/`--end` for a downtime that starts immediately and never ends. Bare durations in `--start`/`--end` are **future-anchored** (`--end 2h` = two hours from now, unlike the lookback semantics of `--from`), and `--end` must be after `--start` (validated before sending). `--dry-run` and the confirmation text say which monitors are muted and until when.

### `synthetics` — Synthetic Tests

```bash
ddx synthetics list
ddx synthetics get TEST_ID
```

### `on-call` — On-Call Management

```bash
ddx on-call schedules --team backend                                  # team handle or UUID
ddx on-call responders --schedule SCHEDULE_UUID                       # previous/current/next responders
ddx on-call page --team-handle my-team --title "DB replica lag" --urgency high --yes
```

`ddx on-call teams` is a **deprecated alias** — `api/v2/on-call/teams` no longer exists; it now calls `api/v2/team` under the hood. Use `ddx teams list` directly instead.

### `teams` — Datadog Teams

```bash
ddx teams list
ddx teams list --query platform
ddx teams list --mine
ddx teams get platform-team                                           # by UUID or handle; includes memberships by default
```

### `events` — Event Stream

```bash
ddx events search --query "source:deploy" --from 24h
ddx events search --query "@monitor_id:123456" --from 30d   # tags and reserved attrs (source, service, status, host) bare, other attrs need @
```

### `audit-logs` — Audit Trail

```bash
ddx audit-logs search --from 24h
ddx audit-logs search --query "@action:modified" --from 7d
```

### `security` — Security Monitoring

```bash
ddx security rules
ddx security signals --query "status:high" --from 24h
```

### `users` — User Management

```bash
ddx users list
ddx users get USER_ID
```

### `tags` — Tag Management

```bash
ddx tags list
ddx tags hosts HOSTNAME
```

### `cicd` — CI/CD Insights

```bash
ddx cicd pipelines --from 24h
ddx cicd tests --query "@test.status:fail" --from 7d --limit 100
```

Both honour the global `--from`/`--to` window and `--limit`.

### `cloud` — Cloud Integrations

```bash
ddx cloud aws
ddx cloud gcp
ddx cloud azure
```

`aws`/`gcp` use the v2 `integration/{aws,gcp}/accounts` endpoints and fall back to the deprecated v1 integration endpoints on 404. `azure` uses `GET api/v1/integration/azure` (no v2 list endpoint exists).

### `cost` — Cloud Cost Management

```bash
ddx cost query --queries "sum:all.cost{*}.rollup(sum, daily)" --from 7d
ddx cost dimensions                                                   # active billing dimensions, for building --fields
ddx cost attribution --month 2026-06                                  # monthly cost by tag (api/v2/cost_by_tag/monthly_cost_attribution)
ddx cost attribution --month 2026-01 --end-month 2026-06 --tags team,env --sort-name infra_host --sort-direction desc
```

`attribution` replaces the dead v1 `cost_by_org` path; it reads every page (5s sleep between pages per Datadog's rate-limit guidance) and becomes available no later than the 19th of the following month. `--queries`/`--formulas` on `cost query` are repeatable, same top-level-aware comma-splitting as `metrics query`.

### `usage` — Datadog Usage Metering

```bash
ddx usage summary --from 30d
ddx usage hourly --families logs --from 24h                          # hourly usage by product family, auto-paginated
ddx usage hourly --families logs --from 2026-01-05T00 --to 2026-01-06T00  # hours, UTC
ddx usage estimated                                                   # current-month estimated cost (delayed up to 72h)
ddx usage historical --month 2026-05                                  # available no later than the 16th of next month
ddx usage projected                                                   # current month only, available ~12th of the month
ddx usage billable --month 2026-06                                    # billable summary (parent-level orgs only)
ddx usage top-metrics                                                 # every custom metric by hourly average
ddx usage logs-by-index --from 7d --index-name main,archive
ddx usage billing-dimensions                                          # dimension → usage-endpoint key mapping
```

`estimated`/`historical`/`projected`/`billable`/`billing-dimensions` all default `--month` to the current UTC month when omitted. `historical` and `billing-dimensions` are parent-level-organization only.

The rows of `usage` and `cost` are meant to be added up, so all of them are printed: the default `--limit` of 50 does not apply. An explicit `--limit N` keeps the first N, and a note on stderr says so even with `-q`.

### `overview` — Health Snapshot

```bash
ddx overview --from 1h
```

Fetches monitors in alert, active incidents, top error tracking issues (count capped at 5 client-side), and error log count in parallel.

### `config` — Configuration

```bash
ddx config add production --api-key KEY --app-key KEY --site datadoghq.eu
ddx config remove production
ddx config list
ddx config use production
ddx config current
```

## Building

```bash
make build     # → bin/ddx
make install   # → ~/go/bin/ddx
make test      # Run all tests
make lint      # Run golangci-lint (also a blocking CI step)
make clean     # Remove build artifacts
```

## License

MIT
