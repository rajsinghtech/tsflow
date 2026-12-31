# Environment variables

Every variable tsflow reads, with its default. `backend/internal/config/envdoc_test.go` scans the Go source for environment reads and fails when one is missing here, so this list stays in sync with the code.

Nothing here is required beyond credentials: an API key or an OAuth client for the API backend, or bucket settings for S3 and GCS. Some defaults changed in 1.8; see [Upgrading from 1.7](../README.md#upgrading-from-17).

Boolean settings take `true` or `false`, and any other value stops startup. tsflow warns about `TSFLOW_` variables it does not know.

Any variable read through the config helpers also accepts a `VITE_` prefix, for example `VITE_TAILSCALE_API_KEY`. The unprefixed name wins when both are set. This is a leftover from the old frontend build and still works.

## Tailscale API

| Variable | Default | Notes |
|----------|---------|-------|
| `TAILSCALE_API_KEY` | - | API key. Use this or an OAuth client. |
| `TAILSCALE_OAUTH_CLIENT_ID` | - | OAuth client id. Needs the secret too. |
| `TAILSCALE_OAUTH_CLIENT_SECRET` | - | OAuth client secret. Wins over an API key when both are set. |
| `TAILSCALE_OAUTH_SCOPES` | `all:read` | Comma-separated. See [scopes](../README.md#authentication) for a narrower set. |
| `TAILSCALE_AUTH` | - | `oauth`, `api_key`, or `wif`. Unset picks from the credentials that are set, as before. |
| `TAILSCALE_WIF_CLIENT_ID` | - | Federated client id for API calls. Needs `TAILSCALE_AUTH=wif`. |
| `TAILSCALE_WIF_ID_TOKEN` | - | OIDC token. Set one token source only. |
| `TAILSCALE_WIF_ID_TOKEN_FILE` | - | File with the OIDC token. |
| `TAILSCALE_WIF_AUDIENCE` | - | Audience for asking the platform for a token. |
| `TAILSCALE_TAILNET` | `-` | Tailnet name. `-` means the tailnet the credential belongs to. |
| `TAILSCALE_API_URL` | `https://api.tailscale.com` | Must be `https`, except on localhost. |
| `TSFLOW_TAILNETS_FILE` | - | YAML or JSON list of tailnets. Unset means one tailnet, id `default`, from the variables above. Don't set both. An entry's optional `display_name` labels it in the header switcher. An entry's `flow_backend: off` marks an audit-only tailnet and collects no flow logs for it. See [Several tailnets](../README.md#several-tailnets). |
| `TSFLOW_ISOLATE_TAILNET_FAILURES` | `false` | `true` starts the other tailnets when one entry of the tailnets file cannot be set up, for example a missing token file. That entry shows as unhealthy and is retried every minute when only its credentials were missing. |

## Server

| Variable | Default | Notes |
|----------|---------|-------|
| `PORT` | `8080` | |
| `TSFLOW_LISTEN_ADDR` | `127.0.0.1` | IP address to listen on. `0.0.0.0` listens on every interface. The default is `0.0.0.0` in the container image and in header access mode with a trusted proxy outside loopback. |
| `TSFLOW_ALLOWED_HOSTS` | - | Comma-separated hostnames tsflow may be reached by. With access control off, tsflow answers only `localhost`, `*.localhost`, IP addresses, single-label names, `*.ts.net`, `*.svc.cluster.local` and these names, and returns 421 otherwise. With access control on, the check runs only when this is set. Health checks are exempt. |
| `ENVIRONMENT` | `production` | `production` or `development`. |
| `ALLOWED_CORS_ORIGINS` | - | Comma-separated exact origins. Wildcards and patterns are refused. Unset, production allows none and development allows loopback origins only. |
| `TSFLOW_TRUSTED_PROXIES` | - | Proxy IPs or CIDRs allowed to set the client address with `X-Forwarded-For`. That address keys the rate limit (100 requests a minute) and shows in request logs. Unset means the TCP peer. |
| `TSFLOW_MCP_ENABLED` | `false` | Serve a read-only MCP endpoint at `/mcp`. |
| `TSFLOW_METRICS_ADDR` | - | Serve Prometheus metrics at `/metrics` on this address, for example `:9090`. Its own plain listener, never behind access control. A bare port listens on the same address as `TSFLOW_LISTEN_ADDR`. Set it to `PORT` to share the UI listener, which is refused while access control is on. See [Metrics](metrics.md). |
| `TSFLOW_METRICS_TRAFFIC` | `false` | Add traffic metrics: byte, packet and flow counters by traffic type and protocol, and the last 15 minutes by tag, user and port, top 20 each. Needs `TSFLOW_METRICS_ADDR`. See [Traffic metrics](metrics.md#traffic-metrics). |
| `TSFLOW_METRICS_TOP_TALKERS` | `0` | List this many top devices by bytes over the last 15 minutes, up to 100. `0` lists none. Needs `TSFLOW_METRICS_ADDR`. |
| `TSFLOW_LOG_LEVEL` | - | `debug` logs every denied request instead of one per peer and reason a minute. |
| `TSFLOW_ACCESS_LOG` | `sensitive` with access control on, else `off` | Writes a JSON access log line per request to stdout with the caller's login, tailnet, time window, filters and MCP tool. `all` covers every `/api` and `/mcp` request. `sensitive` covers only audit, export and policy reads. `off` turns it off. |

## tsnet serve mode

| Variable | Default | Notes |
|----------|---------|-------|
| `TSFLOW_SERVE` | `false` | Run as a node on the tailnet. Needs OAuth, `TS_AUTHKEY`, `TS_CLIENT_SECRET` or workload identity. |
| `TSFLOW_HOSTNAME` | `tsflow` | |
| `TSFLOW_TAGS` | - | Comma-separated, for example `tag:tsflow`. Required except with a plain auth key. |
| `TSFLOW_FUNNEL` | - | No longer supported. `true` stops startup. |
| `TSFLOW_STATE_DIR` | `./data/tsnet-state` | |
| `TSFLOW_HEALTH_PORT` | - | Plain port serving only `/health` and `/ready`, for probes. Only with `TSFLOW_SERVE=true`. |
| `TS_AUTHKEY` | - | Reusable, tagged auth key that registers the tsnet node. tsflow registers again on every start, so a single-use key fails after the first restart, and auth keys expire. Prefer `TS_CLIENT_SECRET` for long-running installs. `TS_AUTH_KEY` also works. |
| `TS_CLIENT_SECRET` | - | Separate OAuth client secret with the `auth_keys` scope that registers the tsnet node, so the API credential can stay read-only. |
| `TS_CLIENT_ID` | - | Federated client id for the tsnet node. |
| `TS_ID_TOKEN` | - | Set exactly one of these three. |
| `TS_ID_TOKEN_FILE` | - | Read once at startup. |
| `TS_AUDIENCE` | - | |

## Access control

Off unless you set it. See [Internal access control](../README.md#internal-access-control).

| Variable | Default | Notes |
|----------|---------|-------|
| `TSFLOW_ACCESS_MODE` | - | `tsnet` or `header`. |
| `TSFLOW_ACCESS_CAPABILITY` | - | App capability name, for example `example.com/cap/tsflow`. |
| `TSFLOW_ACCESS_GRANTS` | `required` | Setting it turns access control on. `identity` lets any known identity see every tailnet, and is refused with a grant map that limits tailnets. |
| `TSFLOW_ACCESS_TRUSTED_PROXIES` | - | Required in header mode. Identity headers are read only from these CIDRs. `/0` is refused, and ranges wider than `/16` (IPv4) or `/48` (IPv6) log a warning. |
| `TSFLOW_ACCESS_USER_HEADER` | `Tailscale-User-Login` | |
| `TSFLOW_ACCESS_NAME_HEADER` | `Tailscale-User-Name` | |
| `TSFLOW_ACCESS_CAPABILITY_HEADER` | `Tailscale-App-Capabilities` | |
| `TSFLOW_ACCESS_GROUPS_HEADER` | - | Needs a group grant map. |
| `TSFLOW_ACCESS_GROUP_GRANTS` | - | JSON map of group to grant. With extended grants a key can also be a login, a `tag:`, or `*` for every identified person. |
| `TSFLOW_ACCESS_GROUP_GRANTS_FILE` | - | Same map from a file. Don't set both. |
| `TSFLOW_ACCESS_EXTENDED_GRANTS` | `false` | `true` turns on login, `tag:` and `*` grant keys and plane-scoped grants. |
| `TSFLOW_ACCESS_PLANE_HEADER` | - | Header naming the plane a request came through. A grant with `"plane"` matches only that plane, and one without matches only requests with no plane. Needs extended grants and `TSFLOW_ACCESS_LOCAL_WHOIS=off`. |
| `TSFLOW_ACCESS_LOCAL_WHOIS` | `auto` | `auto`, `off`, or `require`. Header mode only. |
| `TSFLOW_ACCESS_TAILSCALED_SOCKET` | tailscaled default | Setting it makes the socket required. |
| `TSFLOW_ACCESS_AUTOSCOPE` | `off` | `user` or `groups` preselects the viewer's devices. |

## Storage and polling

| Variable | Default | Notes |
|----------|---------|-------|
| `TSFLOW_DB_PATH` | `./data/tsflow.db` | New directories and database files are readable only by their owner. |
| `TSFLOW_SKIP_DB_BACKUP` | - | `1` skips the copy made before the 1.7 migration. |
| `TSFLOW_POLL_INTERVAL` | `5m` | |
| `TSFLOW_INITIAL_BACKFILL` | `6h` | Go duration or whole days (`2d`). A tailnets file entry can override it with `initial_backfill`. |
| `TSFLOW_POLL_DELAY` | `2m` | API backend only. Polls stop this far behind now. `0` polls up to now. |
| `TSFLOW_GRAPH_CACHE_MB` | `256` | Cache of closed hours for the graph. Unset under a container memory limit, it is at most an eighth of that limit. `0` turns it off. |
| `TSFLOW_SQLITE_CACHE_MB` | `1024` | SQLite page cache of the writer connection. Unset under a container memory limit, it is at most a quarter of that limit. Read connections keep about 40 MiB each. |
| `TSFLOW_SQLITE_MMAP_MB` | `1024` | SQLite `mmap_size` for every connection. `0` turns mmap off. |
| `TSFLOW_RETENTION` | `720h` | Go duration or whole days (`30d`), at least `1h`. `0` turns cleanup off. Logs and objects older than this are not imported. A tailnets file entry can override it with `retention`. |
| `TSFLOW_MINUTE_RETENTION` | off | Keeps per-minute pair data this long and hourly rollups until `TSFLOW_RETENTION`. At least `1h`. A tailnets file entry can override it with `minute_retention`. See [Tiered retention](tiered-retention.md). |

## Configuration audit logs

Off unless `TSFLOW_AUDIT_ENABLED` is true. See [audit-logs.md](audit-logs.md).

| Variable | Default | Notes |
|----------|---------|-------|
| `TSFLOW_AUDIT_ENABLED` | `false` | Turns on audit ingest, the `/api/audit` routes, the Audit tab, and the MCP audit tools. |
| `TSFLOW_AUDIT_VIEWERS` | empty | Logins or groups (comma separated) who may read audit data when access control is on. Empty allows nobody. `*` allows every caller. With access control off, `*` is required and any other list is refused. |
| `TSFLOW_AUDIT_DB_PATH` | `audit.db` next to `TSFLOW_DB_PATH` | A separate SQLite file, so audit writes never wait on flow writes. |
| `TSFLOW_AUDIT_RETENTION` | `400d` | Accepts Go durations or whole days (`90d`). `0` turns cleanup off. |
| `TSFLOW_AUDIT_POLL_INTERVAL` | `2m` | At least `10s`. |
| `TSFLOW_AUDIT_BACKFILL` | `90d` | How far back the first poll reads. |
| `TSFLOW_AUDIT_MAX_OBJECTS_PER_POLL` | `500` | Objects read per poll for the object-store backends. |
| `TSFLOW_AUDIT_BACKEND` | off | `gcs`, `s3`, `api`, or `off`. Used by a single-tailnet setup, and as the default for tailnet entries with an `audit:` block. |
| `TSFLOW_AUDIT_BUCKET` | empty | Bucket holding streamed configuration logs. |
| `TSFLOW_AUDIT_PREFIX` | `configuration/` | Key prefix the stream writes under. |
| `TSFLOW_AUDIT_REGION` | empty | S3 region. |
| `TSFLOW_AUDIT_ENDPOINT` | empty | S3-compatible endpoint. |
| `TSFLOW_AUDIT_AUTH` | `gcs_adc` (GCS) | Same values as `TSFLOW_S3_AUTH`. |
| `TSFLOW_AUDIT_ROLE_ARN` | empty | Role to assume with `aws_default`. |
| `TSFLOW_AUDIT_WEB_IDENTITY_TOKEN_FILE` | empty | Web identity token for that role. |

## Flow backend and buckets

| Variable | Default | Notes |
|----------|---------|-------|
| `TSFLOW_FLOW_BACKEND` | `api` | `api`, `s3`, or `gcs`. Unset with an S3 endpoint and keys set means `s3`, as before. |
| `TSFLOW_S3_AUTH` | `static` | `static`, `aws_default`, or `gcs_adc`. |
| `TSFLOW_S3_BUCKET` | `tailscale-logs` (self-hosted S3) | Required for `gcs`, `aws_default`, and AWS or Google Cloud Storage endpoints. |
| `TSFLOW_S3_PREFIX` | `network/` | Two tailnets can't read the same bucket and prefix. |
| `TSFLOW_S3_ENDPOINT` | - | S3-compatible endpoint URL. |
| `TSFLOW_S3_REGION` | `garage` (static) | `aws_default` uses the SDK region. |
| `TSFLOW_S3_ACCESS_KEY_ID` | - | |
| `TSFLOW_S3_SECRET_ACCESS_KEY` | - | |
| `TSFLOW_S3_PATH_STYLE` | `true`, `false` with `aws_default` | Path-style bucket addressing. |
| `TSFLOW_S3_LOOKBACK` | `15m` | Listing overlap for late objects. |
| `TSFLOW_S3_MAX_OBJECTS_PER_POLL` | `500` | With a larger backlog, at least half goes to the newest objects, enough to cover those that arrived since the last poll, and the rest to the oldest. The next batch starts right away, one tailnet at a time. |
| `TSFLOW_S3_ROLE_ARN` | - | Role to assume. Needs `TSFLOW_S3_AUTH=aws_default`. |
| `TSFLOW_S3_WEB_IDENTITY_TOKEN_FILE` | - | OIDC token file used to assume that role. |

### Older names that still work

These are read when the `TSFLOW_S3_*` name is unset, in this order.

| Setting | Also read from |
|---------|----------------|
| bucket | `TAILSCALE_LOGS_S3_BUCKET` |
| prefix | `TAILSCALE_LOGS_S3_PREFIX` |
| endpoint | `TAILSCALE_LOGS_S3_ENDPOINT`, `AWS_ENDPOINT_URL`, `endpoint` |
| region | `AWS_REGION`, `AWS_DEFAULT_REGION`, `region` |
| access key | `TAILSCALE_LOGS_S3_ACCESS_KEY`, `AWS_ACCESS_KEY_ID` |
| secret key | `TAILSCALE_LOGS_S3_SECRET_KEY`, `AWS_SECRET_ACCESS_KEY` |

### Read by the cloud SDKs

tsflow doesn't read these itself, but the SDKs do:

- `aws_default` uses the normal AWS chain: `AWS_ROLE_ARN`, `AWS_WEB_IDENTITY_TOKEN_FILE`, `AWS_PROFILE`, instance and pod identity.
- `gcs` and `gcs_adc` use Application Default Credentials, so `GOOGLE_APPLICATION_CREDENTIALS` works.
- `STORAGE_EMULATOR_HOST` points GCS at an emulator and skips credentials. For tests.
