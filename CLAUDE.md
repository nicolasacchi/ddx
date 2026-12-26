# CLAUDE.md — ddx

Go CLI for Datadog. Single binary, JSON output, API key + App key auth. 36 command groups, SQL log parser, multi-metric formulas + scalar queries, custom-metric cardinality cost control, APM stats, **continuous-profiler aggregation** (flame graph + per-endpoint hotspots + per-version diff), full trace waterfalls, Usage Metering v2 + cost attribution billing visibility.

**API**: Datadog REST API v1/v2. Base URL derived from `DD_SITE`: `datadoghq.eu` → `https://api.datadoghq.eu`.

## Authentication

Resolution order (per field, first non-empty wins) — `config.LoadCredentials`:

1. `--api-key` / `--app-key` / `--site` flags
2. The project named by an explicit `--project` flag
3. `DD_API_KEY` / `DD_APP_KEY` / `DD_SITE` env vars
4. `~/.config/ddx/config.toml` `default_project` — consulted only when no API key came from a flag or the environment, so ambient env keys are never mixed with another org's stored app key or site

An explicit `--project` beats the environment on purpose (`--project staging` must not silently hit production keys exported in the shell). An unknown `--project` (`project "x" not found in config (available: ...)`), an unknown `default_project` and an unreadable/malformed `config.toml` are errors, never a silent fall-through to "API key required"; `config add` refuses to overwrite a config file it cannot parse.

Required App Key scopes: `logs_read_data`, `metrics_read`, `monitors_read`, `dashboards_read`, `incidents_read`, `rum_read`, `hosts_read`, `timeseries_query`, `rum_apps_read` (for `pa`), `feature_flag_config_read` and `feature_flag_environment_config_read` (for `flags`).

### Multi-project config

```toml
default_project = "production"

[projects.production]
api_key = "your-api-key"
app_key = "your-app-key"
site = "datadoghq.eu"
```

## Global Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--api-key` | — | DD_API_KEY override |
| `--app-key` | — | DD_APP_KEY override |
| `--site` | `datadoghq.eu` | DD_SITE override |
| `--project` | — | Named project from config |
| `--json` | false | Force JSON output |
| `--jq` | — | gjson path filter |
| `--from` | `1h` | Time range start: bare duration = look-back (`1h`, `7d`, `1h30m`), `now-2h`/`now+2h`, RFC3339, zone-less UTC date/date-time (`2026-03-19`, `2026-03-19T09`, `2026-03-19T09:00:00`, `2026-03-19 09:00`), epoch seconds or ms (a bare number is always an epoch: `0` = 1970) |
| `--to` | `now` | Time range end (same forms) |
| `--limit` | 50 | Max results. Never send a 0 to the API: one-page commands (event searches, notebooks) use `pageLimit()` (1,000 for 0); every other list reads pages with `readList` until the limit, 0 = all, except `hosts list` and `incidents list`: one page (at most 1,000 and 100 rows) for a non-zero limit, every page for 0 or `--all`. The default does not apply to the `usage` and `cost` verbs, whose rows are meant to be summed (see [usage](#usage)), nor to `flags`: all rows are printed |
| `--verbose` | false | Print request/response to stderr |
| `--quiet` | false | Suppress informational notes on stderr (result counts, tips, progress, "more results exist", the agent-mode row-cap note). Warnings and notes about an incomplete multi-request result (e.g. `pa list`) still print |
| `--yes` / `--confirm` | false | Confirm destructive operations (mute/delete/cancel/resolve/submit) |
| `--dry-run` | false | Print the intended mutation and exit without sending |

**Global flag validation** (`validateGlobalFlags` in `internal/commands/root.go`, run from the root `PersistentPreRunE` before any request): a negative `--limit`, an unparseable `--from`/`--to`, and an inverted or empty window (`--from` >= `--to`) are rejected client-side. No subcommand may define its own `PersistentPreRun(E)` — cobra would skip the root's (`TestNoSubcommandOverridesGlobalValidation`). `--verbose` explorer deep links use the resolved site (`client.AppURL()`), not just `DD_SITE`.

## Commands

### logs

```bash
ddx logs search --query "status:error" --from 1h
ddx logs search --query "service:web kube_namespace:prod" --from 4h --limit 20
ddx logs aggregate --query "status:error" --compute "count" --group-by "service" --from 1h
ddx logs aggregate --query "service:web" --compute "avg(@duration)" --group-by "@http.status_code"
ddx logs sql "SELECT service, COUNT(*) FROM logs WHERE status = 'error' GROUP BY service LIMIT 10" --from 1h
```

**API**: `POST /api/v2/logs/events/search` (search), `POST /api/v2/logs/analytics/aggregate` (aggregate, sql)

**logs search flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--query` | `*` | Datadog search query |
| `--sort` | `-timestamp` | Sort: `timestamp` or `-timestamp` |
| `--storage` | — | Storage tier: `indexes`, `flex`, `online-archives` |

**logs aggregate flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--query` | `*` | Datadog search query |
| `--compute` | `count` | Aggregation: `count`, `avg(@field)`, `sum(@field)`, `min(@field)`, `max(@field)`, `median(@field)`, `cardinality(@field)`, `pc75(@field)` (also `pc90`, `pc95`, `pc98`, `pc99`) |
| `--group-by` | — | Field(s) to group by: comma list and repeatable, one `group_by` entry each |
| `--sort` | `-value` | `-value` (highest computed value first), `value`, `name` (A to Z), `-name` |

**--group-by on `logs aggregate` / `rum aggregate`** (`internal/commands/groupby.go`): `--limit` applies to each field and the API allows 10,000 groups in total (product of the limits). With several fields, a default limit or 0 is lowered to the largest value that fits (stderr note, hidden by `--quiet`); an explicit limit that is too high exits 3. Every `group_by` entry carries a `sort` with an explicit `type`, because the API defaults to `alphabetical`: `measure` with the `aggregation` and `metric` of `--compute` for `--sort -value` (default) and `value`, `alphabetical` for `name` and `-name`. `logs sql` uses the same helpers (`sqlGroupSort`), and `apm endpoints`/`errors`/`stats` sort by count with `measureSort`. When a field comes back with as many groups as its limit, all of these print `note: more groups may exist: <fields> reached --limit N` on stderr (`noteGroupsAtLimit`; hidden by `--quiet`), because the API does not say whether it left groups out. `hosts query` and `pa` split `--group-by` with the same `splitGroupBy`.

`logs search --extra-fields`, `logs search --patterns` and `logs sql --extra-columns` are hidden and always exit 3: the API has no such parameters. `removedFlag` (`emit.go`) does the same for flags that never had an effect (`metrics query --raw`, `services list --detailed`, `dashboards search --include-vars`, `incidents get --timeline-from`/`--timeline-to`); `TestNoFlagIsIgnored` fails when a new flag is never read.

**logs sql**: Parses SQL and translates to aggregate API. The SQL is the argument; the hidden `--query` takes it too (not both). See [SQL Parser](#sql-parser) section.

**Log cost-control config groups** (`logs metrics`, `logs archives`, `logs destinations` — each `list`/`get`/`create`/`delete`, `archives`/`destinations` also `update`):

```bash
ddx logs metrics create --name logs.bot.count --query "@user_agent.type:crawler" --compute count --yes
ddx logs metrics create --name logs.page.load.count --query "service:web*" --compute "distribution/@duration" --group-by "@http.status_code:status_code" --include-percentiles --yes
ddx logs archives create --name "Nginx Archive" --query "source:nginx" \
  --destination-json '{"type":"s3","bucket":"my-bucket","integration":{"account_id":"123456789012","role_name":"my-role"}}' --yes
ddx logs destinations create --name "Nginx logs" --query "source:nginx" \
  --forwarder-json '{"type":"http","endpoint":"https://example.com","auth":{"type":"basic","username":"u","password":"p"}}' --yes
```

**API**: `GET/POST/DELETE /api/v2/logs/config/metrics` (metrics), `GET/POST/PUT/DELETE /api/v2/logs/config/archives` (archives), `GET/POST/PUT/DELETE /api/v2/logs/config/custom-destinations` (destinations). `archives update` is a full PUT: it reads the archive first and sends back what was not given (`keepArchiveAttributes`), without which `lookup_attributes` and `partitioning_attributes` could be lost.

| Command | Flag | Default | Description |
|---------|------|---------|-------------|
| `logs metrics create` | `--name` | — | Log-based metric name, e.g. `logs.page.load.count` (required) |
| | `--query` | — | Log search query to filter on |
| | `--compute` | — | `"count"` or `"<aggregation_type>/<path>"`, e.g. `"distribution/@duration"` (required) |
| | `--group-by` | — | Group-by rule(s) `"path[:tag_name]"`, repeatable |
| | `--include-percentiles` | false | Percentile aggregations (distribution metrics only) |
| `logs archives create` | `--name` | — | Archive name (required) |
| | `--query` | — | Filter — matching logs are included (required) |
| | `--destination-json` | — | Raw JSON for the S3/GCS/Azure destination union — not modeled flag-by-flag (required) |
| | `--compression-method` | — | `GZIP` or `ZSTD` |
| | `--include-tags` | false | Store tags in the archive (default: stripped) |
| | `--rehydration-max-scan-gb` | — | Max scan size in GB for rehydration |
| | `--rehydration-tags` | — | Tags added to rehydrated logs, e.g. `team:intake` |
| `logs destinations create` | `--name` | — | Custom destination name (required) |
| | `--forwarder-json` | — | Raw JSON for the http/splunk/elasticsearch/microsoft_sentinel union — not modeled flag-by-flag (required) |
| | `--enabled` | true | Whether matching logs are forwarded |
| | `--forward-tags` | true | Whether tags from forwarded logs are forwarded |
| | `--forward-tags-restriction-list` / `-list-type` | — | Tag keys to filter + `ALLOW_LIST`/`BLOCK_LIST` |

All four `create`/`delete`(/`update`) verbs are write-gated — see the **Write-safety gate** note under `incidents` below.

### monitors

```bash
ddx monitors list
ddx monitors list --tags "env:production" --status alert
ddx monitors get 12345678
ddx monitors search --query "status:alert"
ddx monitors search --query "notification:slack-ops AND priority:p2"
ddx monitors mute 12345678 --yes
ddx monitors unmute 12345678
```

**API**: `GET /api/v1/monitor` (list), `GET /api/v1/monitor/search` (search)

**monitors list flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--tags` | — | Filter by tags |
| `--status` | — | Client-side filter over every monitor: `alert`, `warn`, `ok`, `no_data`; `--limit` applies to the matches |

**monitors search flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--query` | — | Rich search: title, status, team, priority, tag, notification |
| `--sort` | — | Sort: title, status, id, type, created |

### metrics

```bash
ddx metrics query --queries "avg:system.cpu.user{*}" --from 1h
ddx metrics query --queries "avg:cpu{*}","avg:mem{*}" --formulas "query0 + query1"
ddx metrics query --queries "avg:trace.hits{*}" --formulas 'anomalies(query0, "basic", 2)'
ddx metrics query --queries "avg:cpu{*} by {host}" --formulas 'top(query0, 10, "mean", "desc")'
ddx metrics query --metric system.cpu.user --from 1h                           # shortcut: builds avg:<metric>{*}
ddx metrics query --queries "avg:system.cpu.user{*}" --interval 1h30m --from 24h  # Go duration or 1d/2w suffix, not just millis
ddx metrics query --queries "sum:system.disk.used{*}" --strict-types --from 1h   # error (not warn) on sum: over a gauge
ddx metrics list --name-filter "system.cpu"      # case-insensitive substring; * is a wildcard; alias --query; "metrics search" is the same command
ddx metrics metadata system.cpu.user
ddx metrics context system.cpu.user --include-assets
ddx metrics submit --metric custom.gauge --value 42 --tags "env:prod" --yes
```

**API**: `POST /api/v2/query/timeseries` (query), `GET /api/v2/metrics` (list)

**metrics query flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--queries` | — | Metric queries. Repeatable (`--queries "avg:a{*}" --queries "avg:b{*}"`); a single value may also comma-join multiple queries — the split happens outside `{}`/`()`/quotes via the shared `splitQueriesTopLevel` helper (`internal/commands/querysplit.go`), so `"avg:a{x:1,y:2},avg:b{*}"` still works as one value. Alias: `--query` |
| `--metric` | — | Shortcut for a single query: builds `avg:<metric>{*}`. Mutually exclusive with `--queries` |
| `--formulas` | — | Formula expressions referencing query0, query1, etc. Repeatable, same comma-splitting as `--queries` |
| `--interval` | — | Time bucket interval: milliseconds (back-compat, e.g. `300000`), a Go duration (`90s`, `1h30m`), or a day/week suffix (`1d`, `2w`) |
| `--summary` | false | Per series: `points`, `overall` min/max/avg and `buckets`. A null in the response is an interval without a point: it is left out, never counted as 0; a series without points is left out |
| `--strict-types` | false | Error instead of warn when a `sum:` query targets a gauge metric (see below) |
| `--cloud-cost` | false | Query Cloud Cost Management data |

`sum:` applied to a gauge performs a sum temporal rollup and inflates results — a mistake worth flagging. By default `metrics query` prints `warning: <query>: sum: on a gauge applies a sum temporal rollup and inflates results - use avg:/max:, or as_count() on counters` to stderr and proceeds; `--strict-types` turns that into a hard error instead.

**Empty results** (`explainEmptyMetrics` in `internal/commands/metrics_empty.go`): the timeseries API answers the same for a metric that does not exist and for one without data. For each query (or, with `--formulas`, each formula and the queries it refers to) that comes back without a single value, `metrics query` and `metrics scalar` look up the metric in `GET /api/v1/metrics/{name}` and say on stderr which it is: `warning: Datadog has no metric named "x"` (404, printed also with `--quiet`) or `note: no data for "x": the metric exists` (hidden by `--quiet`). stdout and the exit code do not change. At most 10 lookups, 5 seconds in total; a lookup that fails says nothing. Not done with `--cloud-cost`, nor when there is data: the API counts a missing metric inside `query0 + query1` as nothing and returns `query0`, and `query0 / query1` is 0 when `query0` does not exist, without a sign of it.

**metrics list** (`internal/commands/metrics_list.go`): `--name-filter` matches names client-side over the complete list — `page[size]=10000`, following `meta.pagination.next_cursor` — and `--limit` cuts the matches afterwards (stderr note with the total, hidden by `--quiet`). Without a name filter the list stops at `--limit`; when the API has a next page the note says `showing N, more exist` without a total, which is unknown. `--limit 0` returns every metric. Every page sends `window[seconds]` (`metricsListWindowSeconds`): 86400 by default, because the API's own default of one hour leaves out metrics that arrive later or less often, such as those of cloud integrations; with `--from`, the time since then. More than the API's maximum of 60 days, or a `--from` not in the past, exits 3. The window always ends now: a `--to` in the past prints a warning and is ignored. The window and `filter[tags]` apply together.

**metrics submit** posts one gauge point to the v2 intake (`POST /api/v2/series`): `{"series":[{"metric":..,"type":3,"points":[{"timestamp":<now, POSIX seconds>,"value":..}],"tags":[..]}]}` (`metricsSubmitBody`). v2 points are objects with an explicit timestamp — the v1 `[[ts, value]]` tuples and "0 means now" do not apply, and the API drops points older than an hour.

**metrics context** fails with the API error when its lookups fail (wrong metric name, missing scope) instead of printing a bare `{"metric": ...}`; with `--include-assets`, a single failed lookup is reported in the output as `tags_error` / `related_assets_error` next to the part that worked.

**metrics scalar** — one aggregated number per group (Query Value/Table/Toplist widgets), as opposed to `query`'s timeseries:

```bash
ddx metrics scalar --queries "avg:system.cpu.user{*} by {env}" --from 1h
ddx metrics scalar --queries "sum:trace.web.request.hits{*}","sum:trace.web.request.errors{*}" \
  --formulas "query1 / query0" --reducer sum --from 4h
```

| Flag | Default | Description |
|------|---------|-------------|
| `--queries` | — | Metric queries, e.g. `"avg:system.cpu.user{*} by {env}"` |
| `--formulas` | — | Formula expressions (e.g. `"query1 / query0"`) |
| `--reducer` | `avg` | Aggregator applied to each query: `avg`\|`last`\|`max`\|`min`\|`sum` |

**metrics context flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--include-tags` | true | Include the tag values; `=false` sends `filter[include_tag_values]=false` (tag names only) |
| `--include-assets` | false | Include related dashboards/monitors/SLOs |
| `--scope-tags` | — | Pre-filter tags (comma-separated) |

**Custom-metric cardinality cost control** (`internal/commands/metrics_cardinality.go`) — the levers for finding and capping expensive custom metrics before they blow up the bill:

```bash
ddx metrics volumes system.cpu.user --window 7200
ddx metrics estimate dist.request.latency --groups app,host --pct --hours-ago 49
ddx metrics tag-cardinalities system.cpu.user
ddx metrics tags get http.endpoint.request
ddx metrics tags set http.endpoint.request --metric-type distribution --tags app,datacenter --yes
ddx metrics tags set http.endpoint.request --metric-type distribution --tags app --exclude-tags-mode --yes
ddx metrics tags delete http.endpoint.request --yes
ddx metrics tag-rules list --search my-rule
ddx metrics tag-rules create --name my-rule --metric-name-matches "dd.test.*" --tags env,service --yes
ddx metrics tag-rules update <uuid> --tags env,service,region --yes
ddx metrics tag-rules reorder <uuid-2> <uuid-1> --yes
ddx metrics tag-rules delete <uuid> --yes
```

**API**: `GET /api/v1/metrics/{name}` volumes+estimate (Metrics without Limits™), `GET /api/v2/metrics/{name}/tags` cardinality, `GET/POST/PATCH/DELETE /api/v2/metrics/{name}/tags` tag config, `GET/POST/PUT/DELETE /api/v2/metrics/tag-indexing-rules` tag-rules (+ `POST .../tag-indexing-rules/order` for `reorder`; successor to deprecated `config/bulk-tags`, preview/unstable per spec)

| Command | Flag | Default | Description |
|---------|------|---------|-------------|
| `volumes <metric>` | `--window` | 3600 | Look-back window in seconds, max 2592000 |
| `estimate <metric>` | `--groups` | — | Comma-separated tag keys the metric is queried with, e.g. `app,host` |
| | `--pct` | false | Include percentile aggregators (distribution metrics only) |
| | `--hours-ago` / `--timespan-h` | — / 1 | Look-back offset / window in hours |
| `tags set <metric>` | `--metric-type` | — | `gauge`\|`count`\|`rate`\|`distribution` (required; can't change once a configuration exists) |
| | `--tags` | — | Comma-separated tag keys to make queryable (required) |
| | `--exclude-tags-mode` | false | Treat `--tags` as a deny-list instead of allow-list |
| | `--include-percentiles` | false | Distribution metrics only |
| `tag-rules create` | `--name` | — | Human-readable rule name (required) |
| | `--metric-name-matches` | — | Comma-separated glob patterns the rule applies to (required) |
| | `--tags` | — | Tag keys managed by the rule |
| | `--exclude-tags-mode` | false | Deny-list instead of allow-list |
| | `--ignored-metric-name-matches` | — | Metric name prefixes excluded from scope |
| `tag-rules update <id>` | (same flags, all optional) | — | Omitted flags leave the attribute unchanged; `--rule-order` conflicts return 409 — use `reorder` for atomic re-sequencing |
| `tag-rules reorder <id...>` | — | — | Assigns `rule_order` 1,2,... matching each UUID's position in the arg list |

`tags set` is create-or-update: tries create first, falls back to a partial update on 409. `tag-rules create` assigns `rule_order` server-side as max+1; `tag-rules delete` is idempotent and re-sequences remaining rules to stay dense/1-based. All of `tags set`/`delete` and `tag-rules create`/`update`/`delete`/`reorder` are write-gated.

### incidents

```bash
ddx incidents list
ddx incidents list --all
ddx incidents list --query "state:active severity:SEV-1"
ddx incidents list --query "(state:active OR state:stable) AND team:backend"
ddx incidents get INCIDENT_ID --timeline
ddx incidents facets --query "state:active"
ddx incidents create --title "Checkout errors spiking" --severity SEV-2 --yes
ddx incidents create --title "Elevated 500s" --customer-impacted --customer-impact-scope "EU checkout" --commander <user-uuid> --yes
ddx incidents update 45 --severity SEV-3 --summary "Re-classified after triage" --yes
ddx incidents update 45 --root-cause-file ./rca.md --yes
ddx incidents resolve 45 --root-cause "Backfill drained; self-healed" --yes
```

**API**: `GET /api/v2/incidents/search` (list/facets), `POST /api/v2/incidents` (create), `GET /api/v2/incidents/{uuid}` (get + public-id→UUID resolution), `PATCH /api/v2/incidents/{uuid}` (update/resolve)

**incidents list flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--query` | `state:active` | Faceted search: state, severity, team, commander, etc. |
| `--sort` | `-created` | Sort: created, -created, resolved, -severity, etc. |
| `--all` | false | Fetch every page (loops `page[offset]`/`page[size]=100`, capped at 20 pages) instead of just the first. Without it, a truncated first page prints `incidents.list: showing X of Y (use --all to fetch every page)` to stderr |

**incidents create flags:**

| Flag | Description |
|------|-------------|
| `--title` | Incident title (required) |
| `--severity` | `SEV-1` … `SEV-5` |
| `--summary` | Incident summary (mapped into `fields`, same shape as `update`) |
| `--customer-impacted` | Flag the incident as customer-impacting |
| `--customer-impact-scope` | Required when `--customer-impacted` is set |
| `--commander` | Datadog user UUID; sent as `relationships.commander_user`, not a `fields` entry |

`create` **never sets `fields.slug` or `public_id`** — Datadog assigns the incident number on creation (printed to stderr as `Created incident <public_id>: "<title>" (uuid=...)` on success), so `IR-` numbers are never invented locally.

**incidents get flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--timeline` | false | Include timeline with comments and status changes |

**incidents update flags** (PATCH — only flags you pass are sent; other fields are left untouched):

| Flag | Description |
|------|-------------|
| `--state` | `active`, `stable`, `resolved` (mapped to `fields.state.value`) |
| `--severity` | `SEV-1` … `SEV-5` (mapped to `fields.severity.value`) |
| `--root-cause` | Inline text for `fields.root_cause.value` |
| `--root-cause-file` | Path to file (or `-` for stdin) holding the root-cause text. Mutually exclusive with `--root-cause` |
| `--summary` | Inline text for `fields.summary.value` |
| `--resolved` | RFC3339 timestamp or `now`; auto-set to `now` when `--state=resolved` and not supplied explicitly |

**incidents resolve flags** (shortcut for `update --state resolved --resolved now`):

| Flag | Description |
|------|-------------|
| `--root-cause` | Inline text for `fields.root_cause.value` |
| `--root-cause-file` | Path/`-` for stdin. Mutually exclusive with `--root-cause` |

**ID resolution**: `update` and `resolve` accept the public id (`45`) or the UUID. Public ids trigger one `GET /api/v2/incidents/{id}` to fetch the UUID before the PATCH (the PATCH endpoint requires UUID, not public id). Pass the UUID directly to skip the round-trip.

**Field shape**: each field is sent as `{"type": "...", "value": "..."}`. ddx hard-codes the type for the documented fields (`state`/`severity` → `dropdown`, `root_cause`/`summary` → `textbox`) via `incidentFieldTypes` in `internal/commands/incidents.go`. Add an entry there to surface a new field.

**Write-safety gate**: state-changing verbs refuse unless `--yes`/`--confirm` is passed, exiting code `6` (`write_locked`); `--dry-run` previews the change and sends nothing. Gated verbs (all route through the same `requireConfirm()` in `internal/commands/confirm.go`):

- `incidents create`/`update`/`resolve`
- `monitors mute`/`delete`
- `downtimes create`/`cancel`
- `notebooks delete`
- `metrics submit`
- `metrics tags set`/`delete`
- `metrics tag-rules create`/`update`/`delete`/`reorder`
- `rum retention-filters create`/`update`/`delete`
- `rum metrics create`/`delete`
- `logs metrics create`/`delete`
- `logs archives create`/`update`/`delete`
- `logs destinations create`/`update`/`delete`
- `error-tracking issues set-state`/`assign`
- `on-call page`
- `notebooks edit` **without `--append`** (replaces every cell; `--append` stays ungated)

**Blank selectors** (`refuseBlankFlags`, `refuseBlankLists` in `internal/commands/emit.go`): a write command names there every flag whose blank value widens the effect (`--query`, `--monitor-tags`, `--start`/`--end`, tag and metric-name lists); given but blank, or with a blank list element, it exits 3 before `--dry-run` and the confirmation. `getClient` does the same for `--project` and `--site`. `logs archives update --rehydration-tags ""` is the one documented way to clear a list. A new write flag of this kind goes in `TestWritesRefuseBlankSelectors`.

Recovery ops (`monitors unmute`, `notebooks create`, `notebooks edit --append`) are ungated but still honour `--dry-run`. Automation must pass `--yes` explicitly. Same `DD_APP_KEY` is used for reads and writes.

**`--dry-run` chokepoint**: `getClient` calls `client.SetDryRun(os.Stdout)` when `--dry-run` is set; the client then prints method/URL/body of any state-changing request and returns `client.ErrDryRun` (swallowed by `commands.Execute` → exit 0) instead of sending it. "State-changing" = PUT/PATCH/DELETE and any `c.Post`; reads (GET and `c.PostRead`) keep working. The per-verb dry-run messages above are unchanged (they return before reaching the client). The gate runs before the `--verbose` trace, so under `--dry-run -v` the `> METHOD url` lines list only requests that actually went out (`TestDryRunVerboseTracesOnlySentRequests`). `TestDryRunSendsNoStateChangingRequest` walks the whole cobra tree with a fake transport and fails if a write is sent; its fake answers `{"data":[]}`, which stops `notebooks edit --append` at the parse, so `TestDryRunNotebooksEditAppendSendsNoPut` serves a real notebook and checks the merged PUT is described, not sent. ddx v0.3.1 and earlier had no chokepoint: `notebooks edit --dry-run` sent the PUT.

**Retry rule** (`internal/client/client.go`): transport errors/timeouts and 5xx are retried only for GET/HEAD/PUT/DELETE/OPTIONS and for **read-only POSTs**; HTTP 429 is retried for any method; `Retry-After` is capped at 60s. Search/aggregate/query endpoints MUST call `c.PostRead(...)`; `c.Post(...)` is for writes (incidents create, on-call page, metrics submit, monitors mute/unmute, notebooks create, ...) and is never re-sent after a timeout or 5xx. PATCH is not retried.

**Search truncation hint**: `extractWithMeta` also reads `meta.page.after`; when it is non-empty and the row count equals `--limit`, it prints `<cmd>: showing N, more results exist; raise --limit or use "<cmd> aggregate" for counts` on stderr (logs, rum, traces/spans, events, audit logs, security signals; at `maxPage` it says to narrow the search instead; the `aggregate` clause only where a sibling `aggregate` command exists: logs, rum).

### error-tracking

```bash
ddx error-tracking issues search --from 1d
ddx error-tracking issues search --query "service:web" --persona backend --from 7d
ddx error-tracking issues search --persona all --from 1d       # fans out backend+frontend+mobile, merges results
ddx error-tracking issues get ISSUE_UUID
ddx error-tracking issues set-state ISSUE_UUID --state RESOLVED --yes
ddx error-tracking issues assign ISSUE_UUID --assignee user@example.com --yes
```

**API**: `POST /api/v2/error-tracking/issues/search?include=issue` (search), `GET .../issues/{id}` (get), `PUT .../issues/{id}/state` (set-state), `PUT .../issues/{id}/assignee` (assign)

| Flag | Default | Description |
|------|---------|-------------|
| `--query` | `*` | Filter query |
| `--persona` | `backend` | Error source: `backend`, `frontend`, `mobile`, or `all` (fans out all three and merges) |

**issues set-state flags:**

| Flag | Description |
|------|-------------|
| `--state` | `OPEN`, `ACKNOWLEDGED`, `RESOLVED`, `IGNORED`, `EXCLUDED` (required) |

**issues assign flags:**

| Flag | Description |
|------|-------------|
| `--assignee` | Datadog user UUID, or an email resolved via `GET /api/v2/users` (required) |

`search` rows are the search result (`id`, `total_count`, `impacted_sessions`, `impacted_users`) with the issue's own attributes merged in (`error_type`, `error_message`, `service`, `state`, `file_path`, `function_name`, `first_seen`, `last_seen`, ...): the API returns those only in `included`, and only when asked with `include=issue` (`irMergeIncludedIssues`, joined through `relationships.issue.data.id`).

`set-state` and `assign` are write-gated. `search` truncates results to `--limit` client-side after merging (relevant with `--persona all`, since the merge can exceed the limit) and prints `error-tracking.search: showing X of Y (raise --limit to see more)` to stderr when truncated.

### dashboards

```bash
ddx dashboards list
ddx dashboards get DASHBOARD_ID
ddx dashboards search --query "backend" --sort -modified_at
```

**API**: `GET /api/v1/dashboard` (every page: the API returns 100 per call). `--sort` is client-side: `title`, `created_at`, `modified_at`, `-` for descending; anything else exits 3.

### rum

```bash
ddx rum apps
ddx rum events --query "@type:error" --from 1h
ddx rum events --query "@type:view @view.loading_time:>5000" --from 24h --detailed
ddx rum sessions --from 1h
ddx rum aggregate --query "@type:error" --compute "count" --group-by "@view.url" --from 1h
ddx rum aggregate --query "@type:view" --compute "avg(@view.loading_time)" --group-by "@session.type" --from 4h
```

**API**: `GET /api/v2/rum/applications` (apps), `POST /api/v2/rum/events/search` (events), `POST /api/v2/rum/analytics/aggregate` (aggregate)

Event types: `session`, `view`, `action`, `error`, `resource`, `long_task`, `vital`

**rum aggregate flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--query` | `*` | RUM search query |
| `--compute` | `count` | `count`, `avg(@field)`, `sum(@field)`, `min(@field)`, `max(@field)`, `cardinality(@field)` |
| `--group-by` | — | Facet(s) to group by: comma list and repeatable (e.g., `"@view.url,@session.type"`); limits as for `logs aggregate` |
| `--sort` | `-value` | As for `logs aggregate`: `-value`, `value`, `name`, `-name` |

**rum retention-filters** — which RUM events a `--app` actually retains, `list`/`get`/`create`/`update`/`delete` (scoped by `--app`, required on every subcommand):

```bash
ddx rum retention-filters list --app APP_ID
ddx rum retention-filters create --app APP_ID --name "Errors only" --event-type error --sample-rate 100 --yes
ddx rum retention-filters update FILTER_ID --app APP_ID --sample-rate 50 --yes
ddx rum retention-filters delete FILTER_ID --app APP_ID --yes
```

**API**: `GET/POST/PUT/DELETE /api/v2/rum/applications/{app_id}/retention_filters`

| Flag | Default | Description |
|------|---------|-------------|
| `--app` | — | RUM application ID (required, global to the subcommand group) |
| `--name` | — | Retention filter name (required on create) |
| `--event-type` | — | `session`, `view`, `action`, `error`, `resource`, `long_task`, `vital`, `operation`, `execution_context` (required on create) |
| `--sample-rate` | — | Between 0.1 and 100 (required on create) |
| `--query` | — | RUM search query to filter on |
| `--enabled` | true | Whether the filter is enabled |

**rum metrics** — RUM-based metrics, `list`/`get`/`create`/`delete`:

```bash
ddx rum metrics list
ddx rum metrics create --id rum.sessions.web.count --event-type session --compute count --uniqueness-when match --yes
ddx rum metrics create --id rum.view.duration --event-type view --compute "distribution/@duration" --uniqueness-when end \
  --include-percentiles --group-by "@browser.name:browser_name" --yes
ddx rum metrics delete rum.sessions.web.count --yes
```

**API**: `GET/POST/DELETE /api/v2/rum/config/metrics`

| Flag | Default | Description |
|------|---------|-------------|
| `--id` | — | RUM-based metric name, e.g. `rum.sessions.web.count` (required) |
| `--event-type` | — | As retention-filters, without `operation` and `execution_context` (required) |
| `--compute` | — | `"count"` or `"<aggregation_type>/<path>"`, e.g. `"distribution/@duration"` (required) |
| `--group-by` | — | Group-by rule(s) `"path[:tag_name]"`, repeatable |
| `--include-percentiles` | false | Distribution only; always sent for it, as the API requires, and refused for `count` |
| `--query` | — | RUM search query filter |
| `--uniqueness-when` | — | `match` or `end` — when to count updatable events: required for session and view, refused for the others |

`retention-filters create`/`update`/`delete` and `metrics create`/`delete` are write-gated.

### pa (Product Analytics)

```bash
ddx pa list --query "@type:action" --columns @action.name,@session.id --from 1d --format csv --out actions.csv
ddx pa list --query "@type:action" --columns @action.name --from 2h --sort asc --format jsonl
ddx pa scalar --query "@type:action" --compute count --group-by @type --from 7d
ddx pa scalar --query "@type:view" --compute "cardinality(@session.id)" --group-by "@view.name:50"
ddx pa timeseries --query "@type:view" --compute "cardinality(@session.id)" --interval 1d --from 14d --group-by @device.type
```

Alias `product-analytics`. The **unsampled** event store (15-month retention, raw grain) — `rum events` only sees the events kept by the RUM retention filters. Scope: `rum_apps_read`.

**API**: `POST /api/v2/product-analytics/analytics/list` (list), `.../analytics/scalar`, `.../analytics/timeseries`. Request type `formula_analytics_extended_list_request` (list) / `formula_analytics_extended_request` (scalar, timeseries). In scalar/timeseries `compute` is a **sibling** of the inner `query` (not inside it); list `sort` is an **object** `{"facet":"timestamp","order":"asc|desc"}` (a string 400s); `limit` ≤1000 and there is **no cursor/offset**.

| Flag | Applies to | Default | Description |
|------|-----------|---------|-------------|
| `--query` | all | `*` | Product Analytics search query |
| `--data-source` | all | `product_analytics` | or `product_analytics_occurrence` |
| `--min-interval` | all | `1s` (`DDX_PA_MIN_INTERVAL`) | Minimum spacing of API calls across ALL ddx processes. An explicit `0` disables spacing (also when the env is set); negative is rejected |
| `--cache-bust` | all | true | Append `-@ddx_nonce:<hex>` so the API response cache cannot serve stale data |
| `--columns` | list | — | Comma-separated columns (required); `timestamp` is always returned |
| `--sort` | list | `desc` | `asc` or `desc` |
| `--page-size` | list | 1000 | Rows per call (1-1000) |
| `--max-rows` | list | 0 (all) | Stop after N rows. Under `CLAUDECODE`, default is a 100-row stdout cap (reported on stderr) unless set explicitly (0 = all) or `--out` is used. Global `--limit` does not apply |
| `--format` | all | `json` | list: `json` (streamed array) / `jsonl` / `csv`; scalar/timeseries: `json` / `csv` |
| `--out` | list | — | Write rows to a file (never agent-capped) |
| `--compute` | scalar, timeseries | `count` | `count`, `cardinality(@f)`, `sum(@f)`, `avg(@f)`, `min(@f)`, `max(@f)` |
| `--group-by` | scalar, timeseries | — | `@facet[:limit]` (limit default 20), comma list and repeatable. When a facet has as many distinct values as its limit, a stderr note (not silenced by `--quiet`) says more groups may exist |
| `--interval` | timeseries | `1h` | Go duration or `1d`/`1w` |

**Rate limit** (`internal/ratelimit`, generic — `client.PostRateLimited` takes any bucket): the API allows 60 req/min **per user** (`x-ratelimit-name: analytics_extended_per_user`), shared by every process on the same keys. State lives in `$XDG_STATE_HOME/ddx/ratelimit/<bucket>.{lock,json}` (`XDG_STATE_HOME` is used only if absolute; fallback `~/.local/state/…`, and with no home a per-uid `$TMPDIR/ddx-ratelimit-<uid>`); the `pa` bucket is `product-analytics-<12 hex of sha256(base URL + app key)>` so different orgs/credentials do not throttle each other (the key itself is never written); the state dir must be a real directory owned by us (else treated as unusable); `<bucket>.json` is `{"next_unix_nano": N}`, mutated under `flock` on `<bucket>.lock`. Each call *reserves* the next slot (`max(now,next)` → `next = slot + interval`) under the lock then sleeps outside it. `x-ratelimit-remaining: 0` blocks the bucket until `x-ratelimit-reset`; 429 blocks it until reset (+≤250ms jitter) and retries (max 8 tries); 5xx/network errors back off 1s,2s,4s… (cap 30s); other 4xx return the API error. A stderr note is printed when a wait exceeds 2s (`--quiet` hides it). Hardening: state also carries `block_unix_nano` (server block) which `Wait` re-checks after sleeping, so a block learned by one process reaches processes already waiting; persisted/header-supplied blocks are clamped to `ratelimit.MaxBlock` (2 min); the state dir is created 0700 and the state files 0600 (existing ones owned by us are chmod'ed to match; the state file is written via `os.CreateTemp` in the same dir + rename, never through a symlink); a plain 500 gets 3 attempts in total, with the body snippet in `APIError.Detail`; if the state dir is unusable (read-only HOME, container) ddx prints ONE stderr warning and falls back to the in-process limiter; the blocking `flock` has no timeout (a stuck NFS holder would hang callers - keep `$XDG_STATE_HOME` local); on non-unix the limiter is in-process only. `pa` rejects windows < 1 whole second / `from >= to`, handles SIGINT/SIGTERM (closes the output, reports INCOMPLETE), flushes json/jsonl/csv per page (buffered writes). A `pa list` failure after output went to stdout is wrapped in `commands.StreamedError`: `main` reports it on stderr only (same exit code), so stdout stays a valid json/jsonl/csv document. With `--max-rows`, each page requests `min(page-size, remaining + boundary repeats + 1)` (the +1 makes a full page prove more rows exist, so "truncated" is exact). `pa timeseries` drops the API's trailing bucket at/after `--to`.

**Paging caveats (`pa list`)** — verified live, they differ from the documented contract:
- `from`/`to` are **floored to whole seconds** server-side (`[10500,12500)` behaves as `[10000,12000)`; a window inside one second is a 500). Paging therefore works on the *second* containing the page's last row: desc → next window `[from, floor_s(minTs)+1s)`, asc → `[floor_s(maxTs), to)`. The boundary second is re-fetched and repeats are dropped by exact whole-record match (multiset — identical events are kept).
- A full page inside **one second** cannot advance → hard error (never loops, never drops rows). Every page is also checked to lie inside the requested window.
- The API **caches responses by query shape + minute-rounded from/to** (for minutes): the same shape in the same minutes returns another window's result — also for `scalar`/`timeseries`. ddx adds a unique negated nonce term to every request (`(Q) -@ddx_nonce:<hex>`); one nonce per logical request - transport retries AND `running` re-polls resend the identical body (a fresh nonce would be a new query and could restart the server computation); `--cache-bust=false` disables it.
- `meta.status`: `done` (or absent) ok; `running` is re-issued (up to 5×, 2s apart); `timeout`/still-running → exit 7 (`async_timeout`). Partial data is never returned as complete.
- The run ends with `fetched N rows (api total_count M, K boundary repeats removed)` on stderr; a mismatch is reported explicitly.

### traces

```bash
ddx traces search --query "service:web status:error" --from 1h
ddx traces search --query "service:web" --from 15m --custom-attrs "http.*,peer.hostname"   # keep only matching attributes.custom dotted paths (* = any run)
ddx traces get TRACE_ID
ddx traces get TRACE_ID --service-entry-only
ddx traces get TRACE_ID --include-path service:web
ddx traces get TRACE_ID --include-path @http.method:GET
ddx traces list --service web --from 1h
ddx traces waterfall TRACE_ID
ddx traces waterfall TRACE_ID --json
ddx traces waterfall TRACE_ID --limit 20
```

**API**: `POST /api/v2/spans/events/search` (search/list), `POST /api/v2/spans/analytics/aggregate` and `GetTraceByID` (`get --service-entry-only`), `GetTraceByID` (waterfall — one call, no separate list call)

**get**: the span search over the last 48 hours, one page of 200 spans; a full page with a cursor prints a warning, because more spans may exist. `--service-entry-only` (`traceServiceCounts`) counts by service with the aggregation endpoint, which sees indexed spans only (rounded on traces of more than about 100,000 spans), and with `GetTraceByID`, and prints the one with more spans; each covers for the other when it fails, with a warning. Never take `GetTraceByID` as complete: it can leave out thousands of spans of a large trace with `is_truncated` false, and takes minutes on the largest, so it is not asked above `traceEndpointMax` indexed spans. `--include-path key:value` needs the attributes of the search spans, so it reads up to 4 pages of 5,000 (`searchTraceSpans`), then filters (`spanAttribute`): the key is a field of the span, or else a dotted path under `attributes.custom` (only that with a leading `@`), and numbers and booleans are compared as text. A note on stderr says when spans were read and none matched. Anything but `key:value` exits 3.

**waterfall**: reconstructs the parent/child span tree client-side. Default TTY output is indented text — one line per span with service, resource (operation name), and duration in ms, marked `[ERROR]` on error spans. `--json` (or piping) instead returns a nested tree: `{"span": {...}, "children": [...]}`. Orphan spans (parent not present in the trace) and true trace-roots both attach under a synthetic root, so nothing is dropped even on a partial/re-parented response. `--limit` caps rendered spans (pre-order, root's children first); truncation is noted on stderr (hidden by `--quiet`) — Datadog itself can truncate the raw trace payload server-side (`is_truncated`), which is always reported, or leave spans out without a sign. This command is now **native** — it no longer requires the Datadog MCP server for full trace waterfall views.

### apm

```bash
ddx apm endpoints --service web               # received requests only (@span.kind:server)
ddx apm endpoints --service web --all-spans   # every span of the service
ddx apm stats --service web                   # every span
ddx apm errors --service web                  # every error span
ddx apm dependencies --service web
```

**API**: `POST /api/v2/spans/analytics/aggregate` grouped by `resource_name` (endpoints, stats, errors), `GET /api/v1/service_dependencies[/{service}]` (dependencies)

`endpoints` and `stats` share `spanAggregateBody` + `latencyComputes`: `c0` count, `c1`-`c4` avg/p50/p75/p99 of `@duration` (ns). `endpoints` adds `serverSpans` (`@span.kind:server`) unless `--all-spans`; do not swap it for `@_top_level:1` (also on outgoing calls and jobs, missing on a server span under a proxy span of the same service) or `type:web` (counts framework controller spans too, so requests twice). The API counts indexed spans only (a sample biased towards slow and error traces) and has no per-group error count in the same call, so the help promises neither rates nor errors and points to the `trace.<operation>.hits` metric. `noteEndpoints` recalls the sample on stderr, or explains an empty answer (hidden by `--quiet`).

### profile

```bash
ddx profile list      --service web --query "kube_deployment:web-canary" --from 1h --limit 20
ddx profile aggregate --service web --query "kube_deployment:web-canary" \
                      --type alloc-samples --by endpoint --top 20 --from 7d
ddx profile aggregate --service web --type cpu-time --by function --top 30 --from 1h
ddx profile summary   --service web --from 1h
ddx profile diff      --service web --type alloc-samples \
                      --before-version v1.4.0 --after-version v1.5.0 --from 2d --top 20
ddx profile diff      --service web --type alloc-samples --by function \
                      --before-version v1.4.0 --after-version v1.5.0 --from 2d --top 30
ddx profile get       --event-id "<id from list>" --profile-id "<profile-id from list>" --by info
```

**API**: `POST /profiling/api/v1/aggregate` (aggregate, summary, diff, get's flame views), `POST /api/unstable/profiles/list` (list), `GET /profiling/api/v1/profiles/{profileId}/info?eventId=X&eventScope=profile` (get --by info)

The aggregate endpoint is what the Datadog UI calls to render the flame graph. Returns server-aggregated JSON (no raw pprof bytes). Both endpoints accept the standard `DD-API-KEY` + `DD-APPLICATION-KEY` auth and work on `api.datadoghq.eu` and `app.datadoghq.eu`.

**profile shared flags** (list, aggregate, summary, diff):

| Flag | Default | Description |
|------|---------|-------------|
| `--service` | — | Datadog service name (required) |
| `--env` | `production` | Environment |
| `--query` | — | Additional filter, e.g. `"kube_deployment:web-canary"` |

**profile aggregate flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--type` | `cpu-time` | `cpu-time`, `wall-time`, `alloc-samples`, `heap-live-samples`, `heap-live-size` (Ruby — `alloc-bytes` returns 400) |
| `--by` | `endpoint` | `endpoint` (top-N endpoints from `endpointValues`), `function` (top-N flame leaves), `summary` (totals only) |
| `--top` | `20` | Top N results to display |

**profile get flags** (single-profile drill-down — pulls one profile by ID):

| Flag | Default | Description |
|------|---------|-------------|
| `--event-id` | — | Long base64 event id from `ddx profile list` field `id` (required) |
| `--profile-id` | — | Short base64 profile id from `ddx profile list` field `profile-id` (required) |
| `--by` | `info` | View: `info` (rich per-profile metadata + Ruby GC stats), `endpoint`, `function`, `summary` |
| `--type` | `cpu-time` | Profile type for endpoint/function/summary views |
| `--top` | `20` | Top N for endpoint/function views |

`--by info` returns the per-profile metadata: profileStart/End, host, all tags, system info, **Ruby GC stats** (`heap_live_slots`, `heap_marked_slots`, `minor_gc_count`, `major_gc_count`, `total_allocated_objects`, malloc/oldmalloc increase counters), allocation sampling stats, and full profiler settings. Useful when the `runtime.ruby.*` metrics are not enabled.

`--by endpoint|function|summary` returns the flame-graph data for that one 60-second profile (equivalent to clicking on a profile in the UI explorer's stream view). Internally uses paired `profileIds` + `eventIds` + `eventScopes:["profile"]` arrays in the aggregate request body.

Pipe pattern: `ddx profile list ... --jq '0.{event:id,profile:"profile-id"}'` → copy IDs → `ddx profile get --event-id E --profile-id P`.

**profile diff flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--type` | `cpu-time` | Profile type to compare |
| `--by` | `endpoint` | `endpoint` (per-endpoint delta, joined by endpoint name) or `function` (per-function delta, joined by (function, file) identity — frame indices aren't stable across two independently-captured aggregate responses, so function+file is the only safe join key) |
| `--before-version` | — | Image version tag for the 'before' side, e.g. `v1.4.0` (one of `--before-version` / `--before-query` required) |
| `--after-version` | — | Image version tag for the 'after' side (one of `--after-version` / `--after-query` required) |
| `--before-query` | — | Arbitrary Datadog filter for the 'before' side (alternative to `--before-version`), e.g. `"pod_name:web-canary-X"` or `"@timestamp:[now-2h TO now-1h]"` |
| `--after-query` | — | Arbitrary Datadog filter for the 'after' side |
| `--top` | `20` | Top N rows by absolute delta |

Use `--before-version` / `--after-version` for the common "did this PR regress?" case. Use `--before-query` / `--after-query` for arbitrary diffs (canary-vs-prod, pod-A-vs-pod-B, peak-hours-vs-off-hours). `--by function` is the "which functions got slower/heavier" cut of the same comparison.

**Pre-flight validations** (`profile diff`, and by extension `aggregate`/`get`): a `--query`/`--before-query`/`--after-query` containing `@endpoint:` is rejected outright — it isn't a real filter tag on profiles and would silently match nothing (`profiles_in_window: 0`) rather than erroring; use `--by endpoint` on the output instead. When `profiles_in_window` is 0 on either side of a diff, ddx still returns the comparison but prints `comparison may be unrepresentative — profiles_in_window is 0 on at least one side (before=X, after=Y)` to stderr.

**Inherited `--limit`** controls how many profile uploads the API aggregates server-side (default 50). Higher = more representative aggregation, slower response. Independent from `--top` (which trims the displayed result list).

**Known API limitations** (verified against Datadog's `/profiling/api/v1/aggregate`):

- **No endpoint-scoped flame graph.** The API has no way to scope `--by function` results to a single endpoint. Per-frame data carries no endpoint dimension; only `endpointValues` (flat per-endpoint totals) is exposed. The Datadog UI's Endpoint facet is display-only and doesn't trigger re-aggregation either. Workaround: use `--by endpoint` to find heavy endpoints + `--by function` to find hot leaves across the deployment, then mentally cross-reference (or enable APM-profile correlation in `dd-trace-rb` so per-endpoint allocation tags land on spans).
- **`--type alloc-bytes` returns HTTP 400 for Ruby.** Caught pre-flight with a Ruby-specific error message. Use `alloc-samples` (allocation count) instead.
- **Heap-live samples have no endpoint attribution.** Ruby's retained-heap profiler emits all samples as `_UNASSIGNED_`. `--type heap-live-samples --by endpoint` will emit a stderr hint suggesting `--by function`. The function view IS informative for retained-heap analysis.
- **When continuous profiling is not enabled,** most windows report `profiles_in_window: 0`. `aggregate`/`get` short-circuit that case (empty decode would otherwise be a confusing error) and print `note: 0 profiles in window — nothing to aggregate (is continuous profiling enabled?)` to stderr instead.

**`--jq` is gjson, not jq** (general ddx note worth restating for profile output):

- `list` returns a flat array. Use `0` for first element, `#.id` for all IDs — NOT `data.0` (no `data` key after flattening).
- `aggregate --by endpoint` returns `{top: [...], total, ...}`. Use `top.0.endpoint` for top endpoint, `top.#.endpoint` for the list, `top.#.{e:endpoint,v:value}` for projection.
- `aggregate --by function` returns `{top: [...], ...}`. Use `top.#.function`, `top.#.file`, etc.
- `get --by info` returns the per-profile info object directly. Use `customData.internal.gc.heap_live_slots`, `customData.internal.gc.minor_gc_count`, `tags.#`, `systemInfo.runtime.version`, etc.

**Output shapes:**
- `aggregate --by=endpoint`: `{profile_type, profiles_aggregated, profiles_in_window, total, top: [{endpoint, value, percent_of_total}, ...], metadata}`
- `aggregate --by=function`: `{profile_type, unique_leaf_frames, total, top: [{function, file, line, library, kind, value, percent_of_total}, ...], metadata}`
- `aggregate --by=summary` / `summary`: `{profiles_aggregated, profiles_in_window, summary_values: {cpu-time, wall-time, alloc-samples, heap-live-samples, heap-live-size, ...}, summary_durations, profile_ids, metadata}`
- `diff`: `{profile_type, before_version, after_version, before_endpoints, after_endpoints, top_by_abs_delta: [{endpoint, before, after, delta, percent_change}, ...], before_metadata, after_metadata}`
- `list`: array of profile attribute objects (id, host, pod_name, version, profiler_version, duration, ingest_size_in_bytes, …)

### services

```bash
ddx services list
ddx services get web
ddx services deps web --direction downstream
ddx services deps web --direction upstream --mermaid
ddx services team backend                    # definitions whose owner is the team; [] and a note for an unknown one
```

**API**: `GET /api/v2/services/definitions`, `GET /api/v1/service_dependencies`

| Flag | Default | Description |
|------|---------|-------------|
| `--direction` | `downstream` | `upstream` or `downstream` |
| `--mermaid` | false | Output as Mermaid diagram |

### notebooks

```bash
ddx notebooks list
ddx notebooks get 12345
ddx notebooks search --query "investigation"
ddx notebooks create --name "Title" --cells '[{"type":"markdown","data":"# Summary"}]' --type investigation
ddx notebooks create --name "Report" --cells @cells.json --type report   # cells from a file; @- reads stdin
ddx notebooks edit 12345 --cells '[...]' --append
ddx notebooks edit 12345 --cells @cells.json --yes                        # REPLACES all cells
ddx notebooks delete 12345 --yes
```

`--cells` (create and edit) takes inline JSON, `@path` (read from a file) or `@-` (read from stdin) — `nbReadCells` in `internal/commands/notebooks.go`.

**API**: `GET/POST/PUT/DELETE /api/v1/notebooks`

Cell types of `create` (`notebookCells`): `markdown` (text), `metric` (timeseries graph), `logs` (timeseries of the log count). An unknown type or key, or a title on markdown, exits 3: a cell is never dropped. `--time-span` is checked against the API's list.

`edit` is a PUT that requires `name`, `cells` and `time`: `notebookUpdate` reads the notebook in both modes and sends back name, time, status, metadata and template_variables. If the read fails nothing is sent. `tags` and `dropdown_templates` are not in the PUT schema: a warning prints their old values when they are gone from the answer.

### hosts

```bash
ddx hosts list
ddx hosts list --filter "prod"
ddx hosts list --all
ddx hosts query --tag "env:production" --group-by instance-type
ddx hosts query --tag "env:production" --sort -cpu
```

**API**: `GET /api/v1/hosts`

| Flag | Default | Description |
|------|---------|-------------|
| `--filter` | — | Filter hosts by name (substring match) |
| `--all` | false | Fetch every page (loops `start`/`count` pagination until `total_matching` is reached, capped at 20 pages), sorted by name |

`hosts query` reads the same pages (`readHosts`), so `--group-by` counts every matching host; if the page budget runs out, an `INCOMPLETE` note says so, also with `--quiet`. `readHosts` sorts the pages by name unless `--sort` is given (`--group-by` ignores it), because the API's default order follows the CPU load and moves between two pages. `--sort` takes the API's `sort_field` values (`hostSortFields`); the API silently sorts by cpu for any other, so ddx refuses them.

### slos

```bash
ddx slos list
ddx slos get SLO_ID
ddx slos history SLO_ID --from 7d
```

### downtimes

```bash
ddx downtimes list
ddx downtimes get ID
ddx downtimes cancel ID --yes
ddx downtimes create --scope "env:prod" --monitor-tags "service:checkout" --message "Deploy window" --yes
ddx downtimes create --scope "env:staging" --monitor-id 123 --start now --end 2h --yes
```

**API**: `GET /api/v2/downtime` (list/get), `DELETE /api/v2/downtime/{id}` (cancel), `POST /api/v2/downtime` (create)

**downtimes create flags:**

| Flag | Description |
|------|-------------|
| `--scope` | Scope the downtime applies to, e.g. `"env:(staging OR prod) AND datacenter:us-east-1"` (required) |
| `--monitor-id` | Mute only this monitor id (mutually exclusive with `--monitor-tags`) |
| `--monitor-tags` | Comma-separated monitor tags to mute (mutually exclusive with `--monitor-id`); omit both to mute all monitors in scope |
| `--start` | `now`, RFC3339, epoch, or a bare duration (**future-anchored**: `1h` = one hour from now); omitted = starts immediately |
| `--end` | Same forms (`2h` = two hours from now); must be after `--start` (validated client-side); omitted = never ends |
| `--message` | Message included with downtime notifications |

A blank `--monitor-tags`, `--start` or `--end` exits 3. The `--dry-run` line and the confirmation text say which monitors are muted (`ALL monitors in scope`) and until when (`never ends`).

Only **one-time** schedules are supported — no recurrence modeling. Write-gated.

### synthetics

```bash
ddx synthetics list
ddx synthetics get TEST_ID
```

`list` prints `{"tests": [...], "total": N}`.

### on-call

```bash
ddx on-call schedules --team backend
ddx on-call responders --schedule 3653d3c6-0c75-11ea-ad28-fb5701eabc7d
ddx on-call responders --schedule <id> --position previous,current,next
ddx on-call responders --schedule <id> --at 2026-07-20T10:00:00Z
ddx on-call page --team-handle my-team --title "DB replica lag" --urgency high --yes
ddx on-call page --user-id <uuid> --title "Manual escalation" --urgency low --dry-run
```

**API**: `GET /api/v2/on-call/schedules` (schedules; `--team` is sent as `filter[query]=team.id:<uuid>`, a handle is looked up first), `GET /api/v2/on-call/schedules/{schedule_id}/responders` (responders), `POST /api/v2/on-call/pages` (page)

**on-call responders flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--schedule` | — | Schedule UUID (required) |
| `--position` | `current` | Comma-separated: `previous`,`current`,`next` |
| `--at` | now | RFC3339 timestamp to query responders at |
| `--include` | `responders,responders.shifts,responders.shifts.user` | Comma-separated included relationships |

**on-call page flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--team-id` / `--team-handle` / `--user-id` | — | Target (exactly one required) |
| `--title` | — | Page title (required) |
| `--urgency` | `high` | `low` or `high` |
| `--description` | — | Short summary of the issue or context |
| `--tags` | — | Comma-separated tags, e.g. `service:checkout` |

`page` is write-gated. `ddx on-call teams` is a **deprecated alias** for `ddx teams list` — `api/v2/on-call/teams` no longer exists; the command now calls `api/v2/team` under the hood and prints a deprecation notice.

### teams

Canonical Datadog Teams surface (`api/v2/on-call/teams` doesn't exist; `on-call teams` is kept only as a deprecated alias pointing here).

```bash
ddx teams list
ddx teams list --query platform
ddx teams list --mine --limit 20
ddx teams get 00000000-0000-0000-0000-000000000001
ddx teams get platform-team
ddx teams get platform-team --memberships=false
```

**API**: `GET /api/v2/team` (list), `GET /api/v2/team/{team_id}` (get), `GET /api/v2/team/{team_id}/memberships` (get, merged in by default)

| Command | Flag | Default | Description |
|---------|------|---------|-------------|
| `list` | `--query` | — | Search by team name, handle, or member email (`filter[keyword]`) |
| | `--mine` | false | Only teams the current user belongs to (`filter[me]`) |
| `get <id-or-handle>` | `--memberships` | true | Also fetch and merge team memberships into the output |

`get` only supports lookup by UUID at the API level; if the argument doesn't look like a UUID, ddx lists teams with `filter[keyword]=<arg>` and matches by exact handle before falling back to the by-ID call.

### events

```bash
ddx events list --from 1h                      # --query defaults to "*"
ddx events search --query "source:deploy" --from 24h
ddx events search --query "@monitor_id:123456" --from 30d   # tags and reserved attrs (source, service, status, host) bare, other attrs need @
```

### audit-logs

```bash
ddx audit-logs search --from 24h
ddx audit-logs search --query "@action:modified" --from 7d
```

### security

```bash
ddx security rules
ddx security signals --query "status:high" --from 24h
```

### users, tags, cicd, cases, cloud

```bash
ddx users list
ddx tags list
ddx tags hosts my-host
ddx cicd pipelines --from 24h
ddx cicd tests --query "@test.status:fail" --from 7d --limit 100
ddx cases list
ddx cloud aws
```

`cicd pipelines`/`cicd tests` (`GET /api/v2/ci/pipelines/events`, `GET /api/v2/ci/tests/events`) send the global `--from`/`--to` window as `filter[from]`/`filter[to]` and `--limit` as `page[limit]` (`cicdParams`); without them the API silently applies its own defaults (`page[limit]` is 10; the maximum is 1,000, `maxPageOf`). A full page with `meta.page.after` gives the usual "more results exist" note.

### cost

```bash
ddx cost query --queries "sum:all.cost{*}.rollup(sum, daily)" --from 7d
ddx cost query --queries "sum:aws.cost.amortized{service:ec2}" --from 30d
ddx cost dimensions
ddx cost attribution --month 2026-06
ddx cost attribution --month 2026-01 --end-month 2026-06 --fields "infra_host_on_demand_cost,infra_host_percentage_in_account"
ddx cost attribution --month 2026-06 --tags team,env --sort-name infra_host --sort-direction desc
```

**API**: `POST /api/v2/query/timeseries` (query, cloud-cost path), `GET /api/v2/cost_by_tag/active_billing_dimensions` (dimensions), `GET /api/v2/cost_by_tag/monthly_cost_attribution` (attribution — replaces the dead v1 `cost_by_org`)

| Command | Flag | Default | Description |
|---------|------|---------|-------------|
| `query` | `--queries` | — | Repeatable, same top-level-aware comma-splitting as `metrics query` |
| | `--formulas` | — | Repeatable formula expressions |
| `attribution` | `--month` | previous month | ISO `YYYY-MM` (or RFC3339): `start_month`, and `end_month` unless `--end-month` overrides it. Defaults to the previous UTC month — the newest month with published attribution data |
| | `--end-month` | `--month` | End of the range, for multi-month queries |
| | `--fields` | `*` | Comma-separated cost fields, e.g. `infra_host_on_demand_cost,infra_host_percentage_in_account`; `*` = all |
| | `--tags` | — | Tag keys to break cost down by (`tag_breakdown_keys`) |
| | `--sort-name` / `--sort-direction` | — | Billing dimension to sort by + `asc`/`desc` (always sorted by total cost) |

`attribution` follows `meta.pagination.next_record_id` to the last page and prints every row (see [usage](#usage) for `--limit`), with a **5-second sleep between page requests** per Datadog's stated rate-limit guidance for this endpoint. Data for a given month becomes available no later than the 19th of the following month; parent-level organizations only, not available on the Government (US1-FED) site. Use `dimensions`'s output to build `--fields` (`<dimension>_on_demand_cost`, `<dimension>_percentage_in_account`, etc.).

### usage

```bash
ddx usage summary --from 30d   # sends start_month=YYYY-MM (month precision)
ddx usage hourly --families logs --from 24h
ddx usage hourly --families apm,rum --from 7d --to now
ddx usage hourly --families logs --from 2026-01-05T00 --to 2026-01-06T00   # hours, UTC
ddx usage estimated
ddx usage estimated --month 2026-07 --view sub-org
ddx usage historical --month 2026-05
ddx usage projected
ddx usage billable --month 2026-06
ddx usage top-metrics --month 2026-06 --names my.custom.metric,other.metric
ddx usage logs-by-index --from 24h --index-name main,archive
ddx usage billing-dimensions --month 2026-06 --view all
```

**API**: `GET /api/v2/usage/hourly_usage` (hourly), `GET /api/v2/usage/estimated_cost` (estimated), `GET /api/v2/usage/historical_cost` (historical), `GET /api/v2/usage/projected_cost` (projected), `GET /api/v1/usage/billable-summary` (billable), `GET /api/v1/usage/top_avg_metrics` (top-metrics), `GET /api/v1/usage/logs_by_index` (logs-by-index), `GET /api/v2/usage/billing_dimension_mapping` (billing-dimensions)

| Command | Flag | Default | Description |
|---------|------|---------|-------------|
| `hourly` | `--families` | — | Comma-separated product families, e.g. `"logs,apm"` or `"all"` (required) |
| | `--next` | — | Resume from a `meta.pagination.next_record_id` cursor instead of the first page |
| `estimated`/`historical`/`billable`/`top-metrics`/`billing-dimensions` | `--month` | current UTC month | ISO `YYYY-MM` (or RFC3339); `historical`'s `--month` is required (no default) |
| `estimated`/`historical`/`projected`/`billing-dimensions` | `--view` | `summary`/`active` | `summary`/`sub-org` (cost endpoints) or `active`/`all` (billing-dimensions) |
| `top-metrics` | `--names` | — | Comma-separated metric names to filter to |
| `logs-by-index` | `--index-name` | — | Comma-separated log index names to filter to |

Operational timing notes, checked against the live API: **hourly** usage data lags — recent hours may be incomplete. **estimated** cost covers only the current and previous month, delayed up to 72h, and requires exactly one of `start_month`/`start_date` (a bare request with neither 400s) — ddx supplies the current month by default. **historical** cost for a given month isn't available until no later than the 16th of the following month, and is parent-level-organization only. **projected** cost has no month parameter at all — it always reflects the current month, becoming available around the 12th. **billable** and **billing-dimensions** are parent-level-organization only; billing-dimensions mapping data updates on a monthly cadence. `hourly` (pages of 500) and `top-metrics` (pages of 5000) follow `next_record_id` to the last page.

**Every row is printed** (`printAllRows` in `internal/commands/allrows.go`): callers add these rows up, and the first 50 of 600 look like a total. Every `usage` and `cost` verb that prints a list ignores the default `--limit` and the agent-mode row cap, and prints `[]`, never `null`, when there is nothing. An explicit `--limit N` keeps the first N and states it on stderr (`usage hourly: --limit 5 cut the result to 5 of 600 rows; do not add them up as a total`), also with `--quiet`. If the page budget (1000 pages for `hourly`, 100 for the others) runs out, an `INCOMPLETE` note says so, also with `--quiet`. A new verb whose rows are meant to be summed prints through `printAllRows`, not `printData`.

### flags

```bash
ddx flags list                                   # key, type, variants, on/off per environment
ddx flags list --search checkout --include-archived
ddx flags get new-checkout                       # by key or id: rules and split per environment, last change
ddx flags history new-checkout                   # newest first; without a flag, every flag of the organization
ddx flags history --from 7d
```

**API**: `GET /api/v2/feature-flags` (list, and key → id with the exact `key` filter), `GET /api/v2/feature-flags/{id}` (get), `GET /api/v2/feature-flags/history` (history, and `last_change` of `get`). Offset paging, `page[limit]` at most 50 (the API lowers higher values silently), total in `meta.page.total`. `internal/commands/feature_flags.go`; `feature-flags`, `feature-flag` and `flag` are aliases.

**GET only**: the API also has enable/disable, allocation and approval endpoints; ddx does not call them.

- `list` leaves archived flags out unless `--include-archived`. It has no rules: the API returns them (`allocations`) for a single flag only. `overrides` (environment → variant) is printed when a variant is forced on everybody.
- `get`: environments where the flag is on come first. `rules` are the allocations in evaluation order: `when` (one string per targeting rule, any of them matches; conditions inside one are joined with AND), `split` (percent per variant), `exposure_percent` for a schedule with one step or `rollout.steps` for several, `status` (`draft` is not in effect), `key` (what SDKs report in exposure events). `last_change` costs one more request; if it fails, a warning on stderr replaces it.
- `list` and `history` print every row; only an explicit `--limit` cuts, and stderr says so, also with `--quiet`.
- `history` reads the whole history unless `--from`/`--to` are given; the global 1h default does not apply. A change of the rules has `rules_before`/`rules_after`; other values are repeated in `from`/`to` up to 200 characters.
- `staleness` comes from `staleness_details` and is left out when `ACTIVE`; the top-level `staleness_status` of the API is a legacy field that is always `ACTIVE`. `updated_by` and `by` are user ids (`ddx users get ID`).
- An unknown key exits 4.

### service-catalog, scorecards, investigations, network

```bash
ddx service-catalog list
ddx scorecards list --name Observability --limit 20
ddx scorecards rules --enabled-only --custom-only
ddx scorecards rules --name "Code Repos Defined"
ddx investigations list
ddx investigations list --monitor-id 12345678 --limit 10
ddx network devices
ddx network connections --from 1h
ddx network connections --group-by client_service,server_service --from 4h
ddx network dns --group-by network.dns_query --from 4h
```

All three of `scorecards`, `investigations`, and `network` were repointed off dead endpoints this release (checked against the live API):

| Command | Old (404) | New |
|---------|-----------|-----|
| `scorecards list` | `api/v2/scorecards` | `GET api/v2/scorecard/scorecards` |
| `scorecards rules` | `api/v2/scorecards/rules` | `GET api/v2/scorecard/rules` (optionally merges parent scorecard via `?include=scorecard`) |
| `investigations list`/`get` | `api/v2/security_monitoring/investigations` | `GET api/v2/bits-ai/investigations` — this is **Bits AI** investigations, not Security Monitoring; preview/x-unstable API |
| `network connections`/`dns` | `api/v2/network/flows` (`network flows` command **removed**) | `GET api/v2/network/connections/aggregate` / `GET api/v2/network/dns/aggregate` (Cloud Network Monitoring) |

**scorecards list flags:** `--id`, `--name`, `--description` (all partial/exact match filters).

**scorecards rules flags:** `--rule-id`, `--name`, `--description`, `--enabled-only`, `--custom-only`, `--include-scorecard` (default true).

**investigations list flags:** `--monitor-id` (`filter[monitor_id]`, must be an integer). `--limit` drives offset pagination (`page[offset]`/`page[limit]`, max 100/page) — values above 100 fetch additional pages.

**network connections/dns flags:**

| Flag | Default | Description |
|------|---------|-------------|
| `--group-by` | `client_service,server_service` (connections) / `network.dns_query` (dns) | Fields to group by: comma list and repeatable (max 10) |
| `--query` | — | Free-form query, e.g. `"(client_team:networks OR client_team:platform) AND server_service:x"` — takes precedence over `--tags` |
| `--tags` | — | Comma-separated tags to filter by (ignored if `--query` is set) |
| `--network-limit` | 100 | Max rows returned (server-side cap, max 7500) |

**Cloud Network Monitoring (CNM) must be enabled on the org** for `network connections`/`network dns` — without it Datadog returns a bare `400 Bad Request` (not 403) even for an otherwise spec-valid request.

### overview

```bash
ddx overview --from 1h
```

Parallel fetch: monitors in alert, active incidents, top error tracking issues (`top_errors` = issue count, capped client-side at 5 because the issues-search schema has no limit field; the request sorts by `order_by=TOTAL_COUNT`, the documented default), error log count.

### config

```bash
ddx config add production --api-key KEY --app-key KEY --site datadoghq.eu
ddx config remove production
ddx config list
ddx config use production
ddx config current
```

## SQL Parser

`ddx logs sql` parses SQL and translates to the Datadog aggregate API (`POST /api/v2/logs/analytics/aggregate`).

### Supported SQL

| SQL | Translates To |
|-----|---------------|
| `COUNT(*)` | `compute: [{aggregation: "count"}]` |
| `AVG(@duration)` | `compute: [{aggregation: "avg", metric: "@duration"}]` |
| `SUM(@field)`, `MIN`, `MAX` | Same pattern |
| `WHERE status = 'error'` | `filter.query: "status:error"` |
| `WHERE a = 'x' AND b = 'y'` | `filter.query: "a:x b:y"` |
| `WHERE @code > 400` | `filter.query: "@code:>400"` |
| `WHERE service IN ('a','b')` | `filter.query: "service:(a OR b)"` |
| `GROUP BY field` | `group_by: [{facet: "field"}]` |
| no `ORDER BY` | every facet: `group_by.sort: {type: "measure", aggregation, metric, order: "desc"}` of the first aggregate |
| `ORDER BY AVG(@duration) ASC` | the same with that aggregate and order (`desc` when omitted); also by `SELECT` alias or position |
| `ORDER BY field` | that facet `type: "alphabetical"`, the others as with no `ORDER BY` |
| `ORDER BY a, b` | exit 3: the API cannot sort by several keys |
| leftover text (`NULLS LAST`, `COUNT(*) * 1`, table alias, `OFFSET`) | exit 3, no request, like every parse error: the parser must reach the end of the query, or later clauses would be dropped silently |
| `LIMIT N` | `group_by.limit: N`, per facet (API default 10) |
| `SELECT service, COUNT(*), AVG(@duration)` | Multiple aggregates → multiple `compute` entries |
| `HAVING COUNT(*) > 100` | Filter on the first aggregate, applied client-side to the returned buckets (`>`, `>=`, `<`, `<=`, `=`) |
| `DATE_TRUNC('hour', timestamp)` | `compute.type: "timeseries"` with the matching `interval` (`minute`, `hour`, `day`) |

### Not Supported

JOIN, UNION, subqueries, CTEs (`WITH`), window functions. Shows error pointing to Datadog MCP `analyze_datadog_logs` for complex SQL.

## Output

- **TTY**: Tables (go-pretty) for commands with table definitions (`commandColumns` in `internal/output/table.go`), JSON otherwise. A column key is looked up on the row, then under the row's `attributes` (v2 rows such as `logs search` are passed through unflattened so `--jq` paths stay stable). Tables never render under `go test` or when piped, so `TestEveryTableFillsEveryColumn` renders each definition from a row in the shape its command passes: a new table definition needs a fixture there
- **Piped**: Always JSON
- `--json`: Force JSON on TTY
- `--jq`: gjson filter (NOT jq syntax). Array: `#.field`. Object: `#.{a:a,b:b}`
- JSON is printed without HTML escaping: `<`, `>` and `&` in log messages, queries and URLs appear as themselves, not as `\u003c`/`\u003e`/`\u0026` (`newEncoder` + `unescapeHTML` in `internal/output/output.go`)

An empty `--jq` result against non-empty data prints a 5-line gjson cheat-sheet to stderr once per process (`internal/output/filter.go`, `helpersFilterCheatSheet`) — covers `#.field`, `#.{a:a,b:b}`, `#(x=="y").id`, and `data.0.attributes`. Never printed to stdout, and never fires for a legitimately empty `[]`/`{}`/`null` input (nothing there to plausibly match against).

### Exit Codes

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1 | API/network error |
| 2 | Auth error (401/403) |
| 3 | Validation (400, 409, 422, or arguments ddx knows the API rejects: flags such as `--extra-fields`, a `--limit` too high for several `--group-by` fields) |
| 4 | Not found (404) |
| 5 | Rate limited (429) |
| 6 | Write refused — confirmation required (`write_locked`); re-run with `--yes` |

Shared table (`clicore/cierrors.ExitCodeFor`).

## Architecture

```
cmd/ddx/main.go              Entry point, exit codes
cmd/ddx/version.go           resolveVersion: stamped version, else the module version, else "dev"
internal/
  client/client.go            HTTP client, DD auth headers, retries, dual pagination
  client/errors.go            APIError with ExitCode(), hints
  client/ratelimited.go       PostRateLimited — shared-limiter POST with 429/5xx retry
  ratelimit/                  cross-process flock rate limiter (bucket state under XDG_STATE_HOME)
  commands/root.go            Root command, global flags, getClient()
  commands/confirm.go         requireConfirm()/dryRun() — the write-safety gate
  commands/hints.go           missingCommands + explainFlagError() — what to run instead of a wrong command or flag
  commands/emit.go            emitf/emitln/emit (user-facing text) + mustRequireFlag (panics on a flag-name typo)
  commands/allrows.go          printAllRows() — uncapped output for rows that get summed (usage, cost)
  commands/listpages.go        readList() — pages of a list until --limit, with the "more results exist" / INCOMPLETE notes
  commands/paginate.go         paginateOffset() — shared offset-pagination loop (v1 start/count, v2 page[offset]/page[size])
  commands/querysplit.go       splitQueriesTopLevel() — comma-split outside {}/()/quotes, shared by metrics/cost query --queries/--formulas
  commands/feature_flags.go    flags list/get/history — read-only feature flags
  commands/groupby.go          splitGroupBy()/aggregateGroupBy() — --group-by lists and the 10,000-group ceiling
  commands/metrics_empty.go    explainEmptyMetrics() — unknown metric or no data, on an empty metrics query
  commands/metrics_list.go     fetchMetricsList() — cursor paging + client-side name filter
  commands/logs_config.go      logs metrics/archives/destinations config groups (new)
  commands/metrics_cardinality.go  volumes/estimate/tag-cardinalities/tags/tag-rules (new)
  commands/metrics_scalar.go   metrics scalar (new)
  commands/pa.go               pa list/scalar/timeseries — Product Analytics (keyset paging, cache-bust)
  commands/teams.go            teams list/get — the api/v2/team surface (new)
  commands/*.go               One file per command group (52 files)
  config/config.go            TOML config, multi-project, credential resolution
  output/output.go            JSON/table dispatcher, TTY detection
  output/table.go             go-pretty table rendering, column definitions
  output/filter.go            gjson --jq filter + empty-result cheat-sheet hint
  sqlparse/sqlparse.go        SQL tokenizer + parser for logs sql
  sqlparse/sqlparse_test.go   Parser tests
  timeparse/timeparse.go      Relative/absolute/epoch time parsing (now-X, now+X, UTC dates)
```

## Conventions

- **Lists** go through `readList` with a `pagedList`: path, paging parameters, largest documented page, where the total is. It asks for one row over `--limit`, so the note on stderr is exact. Page sizes come from the public API reference: 100 for most v2 lists (teams, memberships, users, cases, service definitions, scorecards, security rules, on-call schedules, investigations), 500 for network devices, 1,000 for monitors, SLOs and tag rules. An endpoint not documented to page is safe too: a page that repeats the previous one ends the list. A list that ends before the total the API reports prints an `INCOMPLETE` note, also with `--quiet`.
- **Wrong calls** (`internal/commands/hints.go`): a command name ddx does not have goes in `missingCommands` with one sentence on what to use; a spelling that can only mean one thing becomes a cobra alias or a hidden flag. `explainFlagError` keeps the text of the original error and appends the hint after `; `, so stdout JSON and stderr both carry it and the exit code stays 1.
- **URL path segments** built from arguments or flags (IDs, metric names, hostnames, app IDs) go through `url.PathEscape` — an ID can never change the endpoint or add a query string (`TestPathSegmentsAreEscaped`).
- **User-facing text** to `cmd.OutOrStdout()`/`cmd.ErrOrStderr()` uses `emitf`/`emitln`/`emit`, not bare `fmt.Fprintf` (errcheck); data goes through `printData`.
- **Required flags** use `mustRequireFlag(cmd, "a", "b")` rather than an unchecked `cmd.MarkFlagRequired`.
- **Lint is a blocking CI step** (`.golangci.yml`, golangci-lint v2: errcheck, govet, ineffassign, staticcheck, unused, bodyclose, misspell, unconvert, unparam). Run `make lint` before pushing; the binary must be built with a Go version >= the one in `go.mod`.
- **New commands get a request test**: add a row to `TestCommandRequests` (`internal/commands/requests_test.go`), which runs the real cobra command against a capturing transport and pins method, path, query and body.
- **Examples must work as written**: `TestExamplesAreComplete` (`internal/commands/examples_test.go`) runs every `ddx` line of README.md, this file and the help texts against a fake transport, and fails when one does not parse or lacks a required flag or `--yes`.

## Releasing

```bash
git tag -a v0.4.0 -m "ddx v0.4.0" && git push origin v0.4.0
```

Pushing a `v*` tag runs `.github/workflows/release.yml`: it checks the tag points at a commit on `main`, re-runs the tests, then goreleaser (`.goreleaser.yml`) publishes a GitHub release with `ddx_<version>_<os>_<arch>.tar.gz` for linux/darwin × amd64/arm64, `checksums.txt` and a changelog built from the commit subjects since the previous tag (`docs:` and `test:` commits are left out). CI runs `goreleaser check` on every PR so the config cannot rot between releases.

**Version reported by `ddx --version`** (`resolveVersion` in `cmd/ddx/version.go`): the value stamped with `-X main.version=` (make: `git describe`; goreleaser: `v<version>`), else the module version the Go toolchain records (`go install ...@v0.4.0` → `v0.4.0`), else `dev`.

## HTTP Client

- **Auth**: `DD-API-KEY` + `DD-APPLICATION-KEY` headers
- **Base URL**: `https://api.{DD_SITE}` (e.g., `https://api.datadoghq.eu`)
- **Timeout**: 30s per request
- **Retries**: Max 3 on 429 or 5xx, exponential backoff (1s, 2s, 4s) + jitter; a 429's `Retry-After` or Datadog's `X-RateLimit-Reset` (seconds) sets the wait instead, capped at 60s. When the retries are used up the error keeps the server's own message: `503: upstream index unavailable (failed after 3 retries)`
- **Pagination**: Cursor-based (v2 APIs: logs, RUM, spans) and offset-based (v1 APIs: monitors, dashboards)
- **Error parsing**: Handles both v1 (`{"errors": ["msg"]}`) and v2 (`{"errors": [{"detail": "msg"}]}`) formats
