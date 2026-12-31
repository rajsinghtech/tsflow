# Changelog

## v1.8.0 (2026-12-31)

This release adds configuration audit logs, shareable investigations, richer MCP tools and faster ingest, and it tightens several defaults.

**Upgrading from 1.7 can need config changes.** Check Breaking changes first, especially if you run the binary for other hosts, reach tsflow by a custom hostname, or use S3 or GCS.

### Highlights

- Configuration audit logs: an opt-in Audit tab, per-user login history and MCP audit tools
- Investigations you can share by link, with CIDR and `port:` search on the Traffic page
- MCP filters by port, tag and user, cross-tailnet device search, and a flag on every result that says whether the data is complete
- Faster ingest and recovery after an outage, per-tailnet retention, and opt-in tiered retention
- Large graphs grouped on the server, so the browser downloads far less
- Safer defaults: the binary listens on loopback, access settings that used to be ignored now stop startup, and every backend keeps 30 days of data

### Breaking changes

Read this before upgrading from 1.7. Several defaults changed, and some configs that used to start now stop with an error.

#### Network exposure

- **The binary listens on `127.0.0.1` only.** Other hosts can no longer reach a binary install. To accept them, set `TSFLOW_LISTEN_ADDR=0.0.0.0` (or one address) and turn on access control. The container image still listens on `0.0.0.0` inside the container. Header mode with a trusted proxy on another host keeps `0.0.0.0` too, and trusting `::1` also listens there.
- **Compose publishes on loopback.** The Compose file and the documented `docker run` lines now use `127.0.0.1:8080:8080`. If other hosts must reach the container, publish on the address they use and turn on access control. The Compose file also no longer builds from source; uncomment `build: .` to do that.
- **Unknown `Host` headers are refused while access control is off.** `localhost`, `*.localhost`, IP addresses, single-label names, `*.ts.net` and `*.svc.cluster.local` work. If you reach tsflow by another name, such as `tsflow.example.com`, add it to `TSFLOW_ALLOWED_HOSTS`. Other names get `421`.
- **Funnel support is removed.** `TSFLOW_FUNNEL=true` stops startup. Unset it and reach tsflow over your tailnet.
- **Unknown command-line arguments are rejected.** Remove any extra arguments from your start command. Configure tsflow with environment variables.
- **`ENVIRONMENT` defaults to `production`.** Cross-origin requests from loopback pages are no longer allowed by default. List the origins you need in `ALLOWED_CORS_ORIGINS`. `*` and regular expressions are refused there; list each origin instead.

#### Access control and configuration

- **`TSFLOW_ACCESS_GRANTS=required` on its own now turns access control on.** Before, it was ignored without another access setting. Configure a grant source, or unset the variable to keep access open.
- **`TSFLOW_ACCESS_GRANTS=identity` with a grant map that limits tailnets stops startup.** The limits were being ignored. Set `TSFLOW_ACCESS_GRANTS=required` to enforce them, or remove the limits.
- **`TSFLOW_ACCESS_TRUSTED_PROXIES` refuses `/0` ranges.** List only your proxy's addresses, for example `100.64.0.10/32`.
- **Metrics can't share the main port when access control is on.** Move `TSFLOW_METRICS_ADDR` to its own port, such as `:9090`, and update your scrape config.
- **A bare metrics port follows the listen address.** `TSFLOW_METRICS_ADDR=9090` now listens where tsflow does. Write `:9090` to listen on every interface.
- **Audit logs need an explicit audience.** With access control off, `TSFLOW_AUDIT_VIEWERS` must be `*`, which lets everyone who can reach tsflow read audit data. To limit it to named viewers, turn on access control.
- **Invalid boolean values stop startup.** `TSFLOW_SERVE`, `TSFLOW_FUNNEL`, `TSFLOW_MCP_ENABLED`, `TSFLOW_METRICS_TRAFFIC` and `TSFLOW_S3_PATH_STYLE` used to fall back to their default on a value like `yes`. Use `true` or `false`.
- **`http://` API URLs are allowed only for loopback.** Switch any other `TAILSCALE_API_URL` or per-tailnet `api_url` to `https://`.
- **tsnet with OAuth requires `TSFLOW_TAGS`.** Set the tags the node should carry, for example `tag:tsflow`. Set only one of `TS_AUTHKEY`, `TS_CLIENT_SECRET` and `TS_CLIENT_ID`.

#### Flow sources and retention

- **S3 and GCS installs keep 30 days of data by default.** They used to keep everything. To keep unlimited history, set `TSFLOW_RETENTION=0` before upgrading, or choose another period such as `2160h`. If an upgraded database holds older object-store data and no retention is set, tsflow stops before deleting it and asks for a value. `720h` accepts the default.
- **Retention must be at least `1h`.** Raise a shorter value, or use `0` to keep everything.
- **AWS and GCS need an explicit bucket.** The `tailscale-logs` default now applies only to self-hosted S3-compatible stores. Set `TSFLOW_S3_BUCKET`, or `bucket` on the tailnets file entry. This includes static keys used with AWS or GCS endpoints.
- **Two tailnets can't read the same objects.** Startup stops when two entries resolve to the same bucket and prefix, for flow logs or audit logs. Give each entry its own `prefix`.

#### Kubernetes

- **The Deployment is hardened and asks for more memory.** `k8s/deployment.yaml` sets a restricted security context and a read-only root filesystem, requests 512Mi of memory and limits it to 2Gi. Carry over any custom sizing, and check that overlays still apply. The Secret, HTTPRoute and volume claim are unchanged.

#### MCP clients

- **Bad input is an error instead of an empty result.** This covers an unknown hostname in `flows_between`, an unknown audit category or device, and audit tools on a tailnet with no audit source (#625, #626). Handle the error in scripts that relied on empty results.

### New

- Configuration audit logs, off by default: an Audit tab, per-user login history, `/api/audit` routes and MCP audit tools, read from a log-streaming bucket or the API (#573)
- MCP audit tools show a diff for policy edits and find devices by hostname or IP (#626)
- MCP filters by `port`, `tag` and `user`, and `search_devices` across every permitted tailnet (#632)
- MCP `new_connections` includes bytes and first-seen time, and flows mark incomplete port lists (#625)
- Windowed MCP results say whether stored data covers the window, and poller status reports any backlog (#636)
- Links to the Traffic page carry the search, selection and traffic types, and search accepts CIDRs and `port:` (#646)
- `retention` and `initial_backfill` per tailnet (#642)
- Opt-in tiered retention with `TSFLOW_MINUTE_RETENTION`: recent data per minute, older data per hour (#644)
- `TSFLOW_ISOLATE_TAILNET_FAILURES` starts the other tailnets when one can't be set up (#628)
- `flow_backend: off` for audit-only tailnets (#643)
- Opt-in grants by login or tag, a default grant, and plane-scoped grants with `TSFLOW_ACCESS_EXTENDED_GRANTS` (#640)
- Structured access log with caller, tailnet and MCP tool, set by `TSFLOW_ACCESS_LOG` (#639)
- Metrics for ingest backlog, audit health and disk space, with example alerts (#637)
- `/ready` endpoint; `/health` answers while the database loads (#595)
- `TSFLOW_SQLITE_CACHE_MB` and `TSFLOW_SQLITE_MMAP_MB`, and per-object ingest timing logs (#563)
- `TSFLOW_LISTEN_ADDR` and `TSFLOW_ALLOWED_HOSTS` (#654)
- Separate tsnet credentials with `TS_CLIENT_SECRET` or a reusable `TS_AUTHKEY` (#656)
- `TSFLOW_RETENTION` and `TSFLOW_INITIAL_BACKFILL` accept day counts such as `30d` (#657)

### Faster

- Ingest writes are merged in memory and inserted in bulk, and rollups and retention use short transactions (#576)
- SQLite cache settings apply to every connection, and `/me` does less work (#563)
- Multi-range analytics reads stay on bounded index scans (#568)
- The Traffic page loads only the selected traffic types (#648)
- Graphs over 1,200 nodes are grouped on the server, with detail loaded on demand (#649)
- After an outage, recent object-store data arrives first and the backlog replays without pausing (#631, #633)
- Hours ingested ahead of a backlog get hourly rollups (#638)
- Retention rebuilds the boundary hour once per pass (#624)
- The per-object metadata index is checked once per start (#629)

### Fixed

- Network Logs filters each flow, sorts every match before capping, and totals all of them (#641)
- Policy matching understands bare ports, CIDRs, hosts, ipsets and autogroups, and marks partial results (#627)
- MCP device tools accept subnet addresses, and the CIDR limit counts devices (#625)
- Reads during retention cleanup no longer return removed data (#621, #631)
- Object stores skip objects older than retention (#633)
- `/api/analytics/new-pairs` treats a device's address and older ids as that device (#651)
- A viewer granted one of several tailnets sees data in the UI (#640, #656)
- `/mcp` works behind `tailscale serve` on loopback (#654)
- A link to an unknown tailnet shows a warning (#643)
- A search with no matches no longer leaves the old graph on screen, peers are clickable, and the log table shows ports (#647)
- Kubernetes readiness probes use `/ready` (#650)
- Stalled object-store and API calls time out, interrupted downloads are retried, and slow flow log fetches are split into smaller ranges (#658)
- Services and static records lookups are cached and time out after 8 seconds (#658)

### Security

- Loopback-only listening for the binary and a `Host` check against DNS rebinding (#654)
- Access settings that were ignored or contradictory now stop startup, and unknown `TSFLOW_*` variables are logged (#656)
- Request body limits, a read timeout, and deadlines on MCP calls (#658)
- New database files are readable only by their owner (#658)
- Extra security headers and a tighter content security policy (#654)
- Hardened Kubernetes manifests and Compose file (#654)

### Behavior changes

- With access control on, audit and policy reads are written to the access log. Set `TSFLOW_ACCESS_LOG=off` to disable it (#656)
- MCP `new_connections` lists the newest pairs first (#625)
- MCP `device_timeline` keeps hourly buckets past 48 hours (#625)
- Port Usage counts only the selected traffic types (#648)
- A first-time viewer who owns no devices lands on Traffic (#643)
- `/api/users` includes shared users (#627)
- Cache sizes scale down to fit a container memory limit when unset (#658)

### Upgrade

- Back up the database before upgrading if you may roll back. 1.8 adds tables and columns on first start.
- 1.7 rejects the new tailnets file fields (`retention`, `initial_backfill`, `minute_retention`, `flow_backend: off`) and the `plane` grant field. Remove them before rolling back, and rewrite day counts in `TSFLOW_RETENTION` and `TSFLOW_INITIAL_BACKFILL` as hours.
- After using tiered retention, read the rollback notes in [docs/tiered-retention.md](docs/tiered-retention.md).

### Dependencies

- Go 1.27.5 (#621)
- Go module updates from Renovate: tailscale.com 1.106.8, modernc.org/sqlite 1.64.0, gin 1.13.0, gin-contrib/cors 1.7.13, gin-contrib/gzip 1.2.12, tailscale.com/client/tailscale/v2 2.13.0, klauspost/compress 1.21.0, MCP go-sdk 1.9.1, cloud.google.com/go/storage 1.72.0, google.golang.org/api, aws-sdk-go-v2, smithy-go, golang.org/x/oauth2 and jsonschema-go
- jsdom 31 (#552) and Node 26 for the frontend build (#541)

## v1.7.1 (2026-10-27)

Upgrading from 1.7.0 needs no config changes. On the first start after the upgrade, tsflow builds per-minute pair row counters in the background (#514). Everything works while it runs; data range reads just keep scanning `node_pairs` until it logs `Pair row counters ready`.

### New

- Opt-in Prometheus metrics at `/metrics` on their own listener with `TSFLOW_METRICS_ADDR`: poller freshness and errors, ingest, DB size, HTTP and MCP latency (#533)
- Opt-in traffic metrics with `TSFLOW_METRICS_TRAFFIC`: counters by traffic type and protocol, top-20 tag, user and port breakdowns, and optional top talkers with `TSFLOW_METRICS_TOP_TALKERS` (#534)
- Grafana dashboard for the Prometheus metrics, plus a sidecar ConfigMap and example alert rules in `k8s/monitoring` (#536)
- Optional display name for each tailnet, shown in the switcher (#488, #487)
- The time bar is a throughput chart in bits per second, with the peak marked (#491)

### Faster

- Pair row counts per minute, so the data range skips the full `node_pairs` scan (#514)
- Overview stats in one pass over the window instead of three SQL scans, with active nodes counted from the same read (#528, #529)

### Fixed

- Physical bytes are credited to the node that logged them (#503)
- Bare-number protocol bytes are kept when a poll merges into an old row (#511)
- The poller keeps API poll boundaries on whole seconds and doesn't backfill logs older than retention after an outage (#526, #527)
- Clock ranges roll by calendar day, so DST doesn't shift them an hour (#518)
- Lookback day counts that overflow are rejected (#516)
- The picked tailnet sticks, and switching tailnets keeps the time window (#492, #519)
- Throughput chart spans the whole window, zeroes quiet buckets and gives the last bucket its width (#521)
- The Coverage strip bins by overlap like the main chart (#507)
- Node bandwidth follows the traffic type filter, and the time bar says it doesn't (#513, #522)
- Port Usage shows distinct peers instead of directional rows (#512)
- Stored pairs are labeled unordered instead of source and destination (#515)
- Network Logs label the time column as the window end (#520)
- Policy auto-fit zoom is capped so small policies aren't blown up (#525)
- Icon buttons say what they do (#493)
- `/mcp` returns JSON-RPC errors when the rate limit or access check rejects a call (#508)
- MCP: allowed scope, sort and `trafficTypes` values are in the schemas, descriptions say where defaults differ from the UI, and `tailnet` is called an argument (#509, #510, #523)
- MCP: `new_connections` reports lookback coverage, `flows_between` CIDRs match stored subnet hosts, scoped `top_talkers` leaves out shared endpoints, and the summed duration can't wrap around (#504, #505, #506, #517)
- A warning is logged once when `X-Forwarded-For` comes from an untrusted peer (#524)

### Behavior changes

- The New tab is gone; old `/new` links open Analytics with the same query string. The new-pairs API and MCP `new_connections` stay (#530)

### Dependencies

- jsdom 30 (#453)
- Go module updates from Renovate: prometheus/client_golang 1.25.0, tailscale.com 1.104.2, modernc.org/sqlite 1.61.0, cloud.google.com/go/storage 1.70.0, google.golang.org/api, aws-sdk-go-v2 and smithy-go (#489, #490, #494–#502, #531, #532, #535)

## v1.7.0 (2026-10-12)

Upgrading from 1.6 needs no config changes. Read [Upgrading from 1.6](README.md#upgrading-from-16) for the few things that look different.

### New

- Several tailnets from one tsflow with `TSFLOW_TAILNETS_FILE`, a header switcher, and a `tailnet` query parameter on data routes (#373, #377, #381, #389)
- Per-tailnet flow log sources: API, S3 or GCS per entry (#393)
- Opt-in workload identity for the Tailscale API and the flow log bucket, plus file-based tsnet tokens (#378, #385, #399)
- Native GCS backend with Application Default Credentials (#378)
- Opt-in access control for internal deploys: tsnet WhoIs or a trusted proxy, capability or group grants (#386, #392, #398)
- Analytics page with ranked talkers and pairs, search, paging and owners (#396, #397)
- Filter the graph and analytics by tag and login (#405)
- New connections: src/dst pairs first seen in the selected window, in the API, MCP and the Me tab (#407)
- Per-device timeline with top peers (#408)
- Me tab for the signed-in viewer (#410)
- Time range in the header and in the URL, with free-text ranges like `last 3 hours` (#415)
- Opt-in read-only MCP server at `/mcp` (#406, #432, #435, #439)
- MCP: relative time ranges like `now-2h` and `last 7d`, a `whoami` tool, week-long rankings that fit the query timeout at 20k devices, and setup docs for Claude Code, Claude Desktop and Cursor (#478, #479, #480, #481)
- `TSFLOW_HEALTH_PORT` for Kubernetes probes in tsnet mode (#399)
- `TSFLOW_TRUSTED_PROXIES` to say which proxies may set the client address (#421)
- Main-branch images at `ghcr.io/rajsinghtech/tsflow:main` (#394)

### Faster

- Hourly rollups for wide graph and stats reads (#390)
- Graph reads in one pass, read in parallel, with closed hours cached in memory (`TSFLOW_GRAPH_CACHE_MB`) (#375, #440, #442, #443)
- Faster device lookups, cache merges and large graph layouts (#371, #387, #413)
- Smaller per-pair protocol and port sums (#441)
- Skip stats scans that are already covered (#376)

### Fixed

- Stats totals, rankings and bounded log reads (#404)
- Active device counts and network log RX bytes (#403)
- Search by user login, and no duplicate devices from flow metadata (#402)
- Late API log messages are no longer dropped: polls stay 2 minutes behind now (#436)
- Flows from nodes with a clock running ahead are stored at their logged time (#419)
- Implausible flow counters are rejected so window sums can't overflow (#409)
- Exit-node traffic with a blanked public side is kept (#426)
- Reply bytes are filed under the service port (#431)
- Bandwidth rates use the store's bucket width (#425)
- Only 100.64.0.0/10 counts as Tailscale, and all of fc00::/7 as private (#428)
- Unreadable flow objects are skipped after five polls (#416)
- Poller errors clear after a good poll, and empty polls show in the status (#417, #427, #447)
- Device list tags win over flow-log snapshots (#418)
- Live graph windows read the filling hour correctly (#437, #438, #444)
- Bare-number protocol keys no longer fail traffic stats (#446)
- Tailscale API 403 and 404 error bodies are kept (#401)
- Policy errors are shown, and the policy panel stays off the zoom controls (#423, #424)
- Header shows a placeholder until totals load, and null device lists are handled (#422, #430)
- IP set ranges are readable in dark mode (#369)

### Security

- `X-Forwarded-For` is trusted only from configured proxies (#412, #421)
- No CORS origin reflection in development mode (#414)
- Header and idle timeouts on every listener (#429)
- SPA trailing-slash redirects stay on the same site (#411)
- Invalid rate limiter settings fall back to defaults (#434)

### Behavior changes

- Physical traffic is left out of totals unless selected (#404)
- `/api/network-logs` serves at most 30 minutes per request (#404)
- Device `id` is the stable node id; numeric ids still work in queries (#402)
- Rate limit is keyed by the TCP peer unless `TSFLOW_TRUSTED_PROXIES` is set (#421)

### Upgrade

- The database migrates on first start and writes `<db>.pre-tailnet` first, for rollback (#368)
- Every 1.6.2 config shape is covered by a test against the current loader
- [docs/environment.md](docs/environment.md) lists every variable, kept in sync by a test

### UI polish

- The Me tab works with the API flow source: device list identities are stored (#458)
- Network Logs list each pair once (#463)
- Network Logs sort headers work from the keyboard (#465)
- A device timeline counts every id of the device (#466)
- Screen readers name graph cards and edges by hostname (#467)
- Escape closes the time range picker (#468)
- More common service ports are named (#470)
- Every device timeline column fits in the chart (#472)
- Dense graphs still render: the slow layout stops at a time budget (#461)
- A crashed graph layout retries fast instead of freezing the tab (#473)
- The Traffic header count is labeled pairs (#471)
- Empty ranges say when the poller can't fetch flow logs (#464)

### Mobile

- The header and time bar fit on phones (#475)
- Phones can hide the Traffic panels, and device details open in a sheet over the graph (#474)
- The graph stays on screen when a device is selected (#476)
- Analytics, New and Me fit phones, with cards for new connections and 44px touch targets (#477)
- The policy graph gets the whole screen on phones (#469)

### Dependencies

- SvelteKit, Vite and the static adapter upgraded together (#370)
- Go module and npm updates from Renovate, including klauspost/compress 1.20.3 (#462, #483)
