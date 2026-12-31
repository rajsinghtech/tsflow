# TSFlow - Tailscale Network Flow Visualizer

A real-time network traffic visualization dashboard for Tailscale networks. Monitor device connectivity, analyze bandwidth usage, and explore network flows with an interactive graph interface.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/traffic-dark.png">
  <img alt="Traffic graph of a small homelab tailnet" src="docs/images/traffic.png">
</picture>

## Installation

### Homebrew (macOS/Linux)

```bash
brew install rajsinghtech/tap/tsflow
```

### Docker

```bash
docker pull ghcr.io/rajsinghtech/tsflow:latest
```

`ghcr.io/rajsinghtech/tsflow:main` tracks main and isn't a release.

### Binary Download

Download from [GitHub Releases](https://github.com/rajsinghtech/tsflow/releases).

## Quick Start

> **Note:** TSFlow requires **Tailscale Network Flow Logs** (Premium/Enterprise plans). Enable it in your [Tailscale admin console](https://login.tailscale.com/admin/logs).

### Run with Homebrew

```bash
export TAILSCALE_OAUTH_CLIENT_ID=your-client-id
export TAILSCALE_OAUTH_CLIENT_SECRET=your-client-secret
tsflow
```

Open `http://localhost:8080`

tsflow listens on this machine only. It has no sign-in of its own, so anyone who can reach it can read your devices, users, traffic and policy file. To share it, use [tsnet serve mode](#tsnet-serve-mode) with [access control](#internal-access-control), or see [Network exposure](#network-exposure).

### Run with Docker

```bash
docker run -d \
  --name tsflow \
  -p 127.0.0.1:8080:8080 \
  -v tsflow_data:/app/data \
  -e TAILSCALE_OAUTH_CLIENT_ID=your-client-id \
  -e TAILSCALE_OAUTH_CLIENT_SECRET=your-client-secret \
  ghcr.io/rajsinghtech/tsflow:latest
```

## Screenshots

All of these use made-up demo data.

**Analytics**: top talkers, ports, protocols and traffic types for the selected window.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/analytics-dark.png">
  <img alt="Analytics page" src="docs/images/analytics.png">
</picture>

**Me**: your own devices, top peers and new connections. Shows up when tsflow knows who you are (see [Internal access control](#internal-access-control)).

<img alt="Me page" src="docs/images/me.png">

**Time picker**: presets, free text like `last 3 hours` or `since 9am`, local or UTC.

<img alt="Time range picker" src="docs/images/time-picker.png">

## Search and sharing

The Traffic search box takes a device name, IP, tag or login, plus `tag:`, `ip:` and `user@` prefixes. It also takes:

- A CIDR, such as `10.20.0.0/24` or `fd7a:115c:a1e0::/48`, bare or after `ip:`.
- `port:443`, `port:80,443` or `port:8000-8100`, which keeps the connections that used one of those service ports. Byte totals still cover all traffic on each matching connection. Only the 20 busiest ports of a connection are kept.

Press `/` to jump to the search box and `Esc` to clear it. When nothing matches, the graph says so and offers any switched-off traffic type that has a match.

The address bar follows the search (`q`), the selected device (`device`) or connection (`edge`), and the traffic types (`types=virtual,subnet`), next to the tailnet and time range. **Copy link** (`t` then `c`) copies all of it. `device` also accepts an address or a unique hostname. Traffic types from a link apply to that visit and don't replace the recipient's saved choice.

## Configuration

### Authentication

TSFlow supports OAuth (recommended) or API key authentication.

**OAuth Setup:**
1. Go to [OAuth clients](https://login.tailscale.com/admin/settings/oauth) in Tailscale Admin
2. Create a new OAuth client with the read scopes for the features you use, or `all:read`
3. Set `TAILSCALE_OAUTH_CLIENT_ID` and `TAILSCALE_OAUTH_CLIENT_SECRET`
4. If you picked individual scopes, list the same ones in `TAILSCALE_OAUTH_SCOPES`

| Scope | Used for |
|-------|----------|
| `devices:core:read` | Device names, owners and tags |
| `logs:network:read` | Flow logs from the API. Not needed when every tailnet reads from a bucket. |
| `policy_file:read` | The Policy page and the rules shown for a connection (optional) |
| `users:read` | Roles and shared users in policy matching (optional) |
| `services:read` | Names of Tailscale Services (optional) |
| `logs:configuration:read` | Audit logs read from the API (optional) |
| `auth_keys` | Registering the node in tsnet mode, together with its tags |

Without an optional scope, the rest of tsflow keeps working.

**API Key Setup:**

An API key carries every permission its owner has and expires. Prefer an OAuth client.

1. Go to [API keys](https://login.tailscale.com/admin/settings/keys) in Tailscale Admin
2. Create a new API key
3. Set `TAILSCALE_API_KEY`

### Several tailnets

The single-tailnet environment variables configure one tailnet with id `default`. To watch more than one, leave `TAILSCALE_TAILNET`, `TAILSCALE_API_KEY`, and the OAuth client variables unset, and set `TSFLOW_TAILNETS_FILE` to a YAML or JSON file. Secrets are not written in the file. Each entry points at an environment variable or a file.

Data routes take an optional `tailnet` query parameter. With one configured tailnet the parameter can be omitted, and the JSON matches a single-tailnet install. With several tailnets, a missing parameter uses id `default` when that id is configured. If it is not, the response is 400 and lists the valid ids. An unknown id is 404. `GET /api/tailnets` returns each id, display name, and poller status, including the last error. The display name is the entry's `display_name` when one is set, and the tailnet name otherwise. With a display name, the entry also has `tailnet`, the tailnet name. It does not return credentials. The UI calls `GET /api/tailnets` once on load. With one tailnet it shows no switcher and leaves data requests unchanged. With several, a header switcher keeps the choice in the `tailnet` query parameter and sends that id on data requests.

**Tailnet switcher**: pick a tailnet from the header. Each entry shows its `display_name`, with the tailnet name and id underneath. Without a `display_name`, the tailnet name is the label. If that name is an opaque Tailscale id (such as `T1234abcd11CNTRL`), the entry's `id` is the label instead. When only one tailnet is visible and it has a display name, the header shows that name without a switcher. A link whose `tailnet` doesn't exist, or that the viewer can't access, opens the default tailnet with a warning.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/tailnet-switcher-dark.png">
  <img alt="Header tailnet switcher open, listing three tailnets named Home, Lab and Cloud" src="docs/images/tailnet-switcher.png">
</picture>

```yaml
tailnets:
  - id: default
    tailnet: example.com
    api_key_env: DEFAULT_TAILSCALE_API_KEY
    s3_prefix: network/
  - id: lab
    tailnet: lab.example.com
    display_name: Lab
    oauth_client_id_file: /secrets/lab/client-id
    oauth_client_secret_file: /secrets/lab/client-secret
    s3_prefix: lab/network/
```

`s3_prefix` is optional. When it is omitted, the tailnet uses `TSFLOW_S3_PREFIX`. `prefix` is the same field. `api_url` and `oauth_scopes` are optional too. `display_name` is an optional label for the header switcher, such as `Lab`. The switcher shows it with the tailnet name and id underneath. `displayName` is the same field. Without it, the switcher shows the tailnet name with the id underneath, or the id when the tailnet name is an opaque Tailscale id. `oauth_scopes` is a comma-separated string or a list. An entry needs either `api_key_env` or `api_key_file`, or both OAuth client id and secret. Do not set both an environment variable and a file for the same secret. An `auth` block (`type: oauth`, `api_key`, or `wif`) is the other way to set credentials. Do not combine it with the flat credential fields. See [docs/workload-identity.md](docs/workload-identity.md).

An entry can also say where its flow logs live. `flow_backend` is `api`, `s3`, `gcs`, or `off`. `bucket`, `region`, `endpoint`, and `s3_auth` (`static`, `aws_default`, or `gcs_adc`) override the matching process settings. A field that is left out inherits the process value, so existing files that only set `s3_prefix` stay valid. Two entries can't resolve to the same bucket and prefix, since both would ingest the same flows. `role_arn` with `web_identity_token_file` assumes that AWS role from the OIDC token in the file (`AssumeRoleWithWebIdentity`). That client does not read `AWS_ROLE_ARN` or `AWS_WEB_IDENTITY_TOKEN_FILE`, so two tailnets can use two token files. Static object-store keys stay on the process.

```yaml
tailnets:
  - id: prod
    tailnet: prod.example.com
    api_key_env: PROD_TAILSCALE_API_KEY
    flow_backend: gcs
    bucket: example-prod-flow-logs
    prefix: network/
  - id: staging
    tailnet: staging.example.com
    api_key_env: STAGING_TAILSCALE_API_KEY
    flow_backend: s3
    s3_auth: aws_default
    bucket: example-staging-flow-logs
    region: us-east-1
    role_arn: arn:aws:iam::123456789012:role/tsflow-reader
    web_identity_token_file: /var/run/tsflow/staging/gcp-token
    prefix: staging/network/
  - id: lab
    tailnet: lab.example.com
    api_key_env: LAB_TAILSCALE_API_KEY
    flow_backend: api
```

`prod` reads a GCS bucket with Application Default Credentials. `staging` assumes a role in another account with a Google-issued ID token. `lab` has no streaming bucket and uses the Tailscale API logs endpoint.

`flow_backend: off` is for an audit-only tailnet, such as one whose plan has no network flow logging. tsflow collects no flow logs for it and rejects object store fields on the entry. Device lookups, policy and audit logs keep working. The switcher marks the tailnet as audit only, and the traffic pages say why they are empty and link to the audit log for viewers who can read it. `GET /api/tailnets` reports it as `poller.flowBackend: "off"`.

`retention` and `initial_backfill` override `TSFLOW_RETENTION` and `TSFLOW_INITIAL_BACKFILL` for one tailnet. Both take Go durations (`96h`) or whole days (`30d`), and `retention: 0` keeps that tailnet's data forever. Left out, they inherit the process values. Older tsflow builds reject a file that uses these fields, so remove them before rolling back. The older build then applies `TSFLOW_RETENTION` to every tailnet and deletes anything older on its first cleanup. To keep that history, first raise `TSFLOW_RETENTION` to the longest per-tailnet value, or set it to `0` if any entry uses `retention: 0`.

```yaml
tailnets:
  - id: prod
    tailnet: prod.example.com
    api_key_env: PROD_TAILSCALE_API_KEY
    retention: 96h
    initial_backfill: 2h
  - id: lab
    tailnet: lab.example.com
    api_key_env: LAB_TAILSCALE_API_KEY
    retention: 30d
```

JSON uses the same fields:

```json
{"tailnets":[{"id":"default","tailnet":"example.com","api_key_env":"DEFAULT_TAILSCALE_API_KEY"}]}
```

By default one entry that cannot be set up, such as one whose token file is missing, stops tsflow. With `TSFLOW_ISOLATE_TAILNET_FAILURES=true` the other tailnets start and that entry is listed as unhealthy: its poller is stopped (`tsflow_poller_up` is 0) and `lastError` says why. Flows it stored earlier stay readable until retention removes them. tsflow tries the entry again every minute and starts it once it works, so a token file that shows up late needs no restart. When the entry's other settings are invalid, such as a misspelled `flow_backend`, its stored flows are left untouched and it stays down until a restart. An audit source that cannot be opened is likewise left off for that tailnet only, until the next restart. A file that does not parse, an unknown field, a missing or duplicate id, and a file where no entry works still stop startup.

### Environment Variables

[docs/environment.md](docs/environment.md) lists every variable tsflow reads, including the older names that still work. A test keeps that list in sync with the code. The tables below cover the common ones.

#### Tailscale Authentication

| Variable | Description | Default |
|----------|-------------|---------|
| `TAILSCALE_OAUTH_CLIENT_ID` | OAuth client ID | - |
| `TAILSCALE_OAUTH_CLIENT_SECRET` | OAuth client secret | - |
| `TAILSCALE_OAUTH_SCOPES` | OAuth scopes (comma-separated) | `all:read` |
| `TAILSCALE_API_KEY` | API key (alternative to OAuth) | - |
| `TAILSCALE_AUTH` | `oauth`, `api_key`, or `wif`. Unset keeps the historical choice. | - |
| `TAILSCALE_WIF_CLIENT_ID` | Federated client id for API calls. Requires `TAILSCALE_AUTH=wif`. | - |
| `TAILSCALE_WIF_ID_TOKEN` | OIDC token for API workload identity. One token source only. | - |
| `TAILSCALE_WIF_ID_TOKEN_FILE` | File containing that OIDC token. | - |
| `TAILSCALE_WIF_AUDIENCE` | Audience used to request a platform token when no token is supplied. | - |
| `TAILSCALE_TAILNET` | Tailnet name (`-` for auto-detect) | `-` |
| `TAILSCALE_API_URL` | API endpoint. Must be `https`, except on localhost. | `https://api.tailscale.com` |
| `TSFLOW_TAILNETS_FILE` | YAML or JSON list of tailnets. Do not combine with the single-tailnet variables above. | - |

#### Server Settings

| Variable | Description | Default |
|----------|-------------|---------|
| `PORT` | Server port | `8080` |
| `TSFLOW_LISTEN_ADDR` | IP address to listen on. See [Network exposure](#network-exposure). | `127.0.0.1`, or `0.0.0.0` in the container image |
| `TSFLOW_ALLOWED_HOSTS` | Comma-separated hostnames tsflow may be reached by. See [Network exposure](#network-exposure). | - |
| `ENVIRONMENT` | `production` or `development` | `production` |
| `ALLOWED_CORS_ORIGINS` | Comma-separated exact origins allowed to call the API cross-origin. Wildcards and patterns are refused. Unset, production allows none and development allows only loopback origins such as `http://localhost:3000` | unset |
| `TSFLOW_TRUSTED_PROXIES` | Comma-separated proxy IPs or CIDRs allowed to set the client address with `X-Forwarded-For`. That address keys the API rate limit (100 requests a minute) and appears in request logs. Unset means the TCP peer is used, so set this when tsflow runs behind a reverse proxy or ingress. Header access mode uses `TSFLOW_ACCESS_TRUSTED_PROXIES` when this is unset. | - |
| `TSFLOW_MCP_ENABLED` | Serve a read-only MCP endpoint at `/mcp`. Off unless set to `true` or `1`. | `false` |
| `TSFLOW_METRICS_ADDR` | Serve Prometheus metrics at `/metrics` on this address, for example `:9090`. Off unless set. See [Prometheus metrics](#prometheus-metrics). | - |
| `TSFLOW_METRICS_TRAFFIC` | Add traffic counters and top-20 tag, user and port breakdowns to `/metrics`. | `false` |
| `TSFLOW_METRICS_TOP_TALKERS` | List this many top devices by bytes in `/metrics`, up to 100. | `0` |
| `TSFLOW_LOG_LEVEL` | `debug` logs every denied request instead of one line per peer and reason a minute. | - |

#### Network exposure

The binary listens on `127.0.0.1`. Set `TSFLOW_LISTEN_ADDR` to another address, or to `0.0.0.0` for every interface. In header access mode with a trusted proxy outside loopback, the default is `0.0.0.0`. The container image sets `0.0.0.0` so published ports work; publish them as `127.0.0.1:8080:8080` to keep tsflow private. When tsflow is reachable from other hosts with access control off, it logs a warning at startup.

With access control off, tsflow checks the `Host` header of each request, so a web page can't reach it by pointing its own DNS name at tsflow's address. It accepts `localhost`, `*.localhost`, IP addresses, single-label names such as `tsflow`, `*.ts.net` and `*.svc.cluster.local`. Add any other name, such as the one your reverse proxy serves, to `TSFLOW_ALLOWED_HOSTS`. Other names get `421`. With access control on, the check runs only when `TSFLOW_ALLOWED_HOSTS` is set. `/health`, `/ready` and `/api/health` skip it.

#### tsnet Serve Mode

TSFlow can embed a Tailscale node and serve itself directly on your tailnet, eliminating the need for a separate Tailscale sidecar container.

| Variable | Description | Default |
|----------|-------------|---------|
| `TSFLOW_SERVE` | Enable tsnet serve mode | `false` |
| `TSFLOW_HOSTNAME` | MagicDNS hostname on the tailnet | `tsflow` |
| `TSFLOW_TAGS` | Comma-separated ACL tags (e.g. `tag:tsflow`). Required except with a plain auth key. | - |
| `TS_CLIENT_SECRET` | Separate OAuth client secret with the `auth_keys` scope for the tsnet node | - |
| `TS_AUTHKEY` | Reusable, tagged auth key for the tsnet node. tsflow registers again on every start, and auth keys expire, so prefer `TS_CLIENT_SECRET`. | - |
| `TSFLOW_STATE_DIR` | tsnet state persistence directory | `./data/tsnet-state` |
| `TSFLOW_HEALTH_PORT` | Also serve `GET /health` and `GET /ready`, and nothing else, on this plain port. For Kubernetes probes, which cannot reach the tailnet. Only valid with `TSFLOW_SERVE=true`. | - |

##### Workload Identity Federation

tsnet mode supports [workload identity federation](https://tailscale.com/kb/1236/workload-identity) as an alternative to OAuth secrets. This lets tsflow authenticate using platform identity (AWS, GCP, GitHub Actions, Azure) without managing secrets.

| Variable | Description | Default |
|----------|-------------|---------|
| `TS_CLIENT_ID` | Federated client ID | - |
| `TS_ID_TOKEN` | ID token from identity provider | - |
| `TS_ID_TOKEN_FILE` | File holding the ID token, read once at startup. For tokens that a sidecar or init container writes. | - |
| `TS_AUDIENCE` | Audience for requesting platform tokens | - |

When `TS_CLIENT_ID` is set, tsflow uses WIF instead of OAuth `ClientSecret` for the tsnet node. The platform token is auto-detected from the runtime environment. Set exactly one of `TS_ID_TOKEN`, `TS_ID_TOKEN_FILE`, or `TS_AUDIENCE`. You must also set `TSFLOW_TAGS`.

tsnet WIF registers the embedded node only. API calls and the flow-log bucket have their own opt-in modes, described in [docs/workload-identity.md](docs/workload-identity.md). `TAILSCALE_AUTH=wif` is the API mode. `TSFLOW_S3_AUTH=aws_default` is the bucket mode. Leaving both unset keeps OAuth, API key, and static S3 keys.

**Requirements:**
- A credential that can register the node: the API OAuth client with the `auth_keys` scope, a separate `TS_CLIENT_SECRET` or reusable `TS_AUTHKEY`, or workload identity federation. A separate credential lets the API one stay read-only, and also works with a tailnets file.
- ACL tags must be allowed for the OAuth client or federated identity to register nodes

**tsnet mode serves on both port 80 (HTTP) and port 443 (HTTPS).**

**Example with OAuth:**

```bash
docker run -d \
  --name tsflow \
  -v tsflow_data:/app/data \
  -e TAILSCALE_OAUTH_CLIENT_ID=your-client-id \
  -e TAILSCALE_OAUTH_CLIENT_SECRET=your-client-secret \
  -e TSFLOW_SERVE=true \
  -e TSFLOW_HOSTNAME=tsflow \
  -e TSFLOW_TAGS=tag:tsflow \
  ghcr.io/rajsinghtech/tsflow:latest
```

**Example with Workload Identity (GCP):**

```bash
docker run -d \
  --name tsflow \
  -v tsflow_data:/app/data \
  -e TAILSCALE_OAUTH_CLIENT_ID=your-client-id \
  -e TAILSCALE_OAUTH_CLIENT_SECRET=your-client-secret \
  -e TSFLOW_SERVE=true \
  -e TSFLOW_HOSTNAME=tsflow \
  -e TSFLOW_TAGS=tag:tsflow \
  -e TS_CLIENT_ID=your-federated-client-id \
  -e TS_AUDIENCE=your-tailnet.org \
  ghcr.io/rajsinghtech/tsflow:latest
```

TSFlow will be accessible at both `https://tsflow.<your-tailnet>.ts.net` and `http://tsflow.<your-tailnet>.ts.net`.

Everyone your tailnet policy lets reach that node can see all of its data. To limit that, set `TSFLOW_ACCESS_CAPABILITY=example.com/cap/tsflow` and grant the capability in your policy file, as described next.

#### Internal access control

Access control is off unless you set it. With the variables below unset, every request behaves as it does today, including `GET /api/tailnets` and the data routes. Health checks stay open either way: `GET /health` and `GET /api/health`.

When it is on, a viewer needs a Tailscale application capability, or membership in a mapped group, unless you set `TSFLOW_ACCESS_GRANTS=identity`. That setting is explicit: any resolved WhoIs identity, or a `Tailscale-User-Login` header from a trusted proxy, can see every configured tailnet, and no identity is 403. whoami and autoscope still work. Unset, or `required`, still requires a capability or a group grant, including when `TSFLOW_ACCESS_MODE` is set. `identity` ignores a grant map, so a map that limits tailnets is refused with it. The capability name is `TSFLOW_ACCESS_CAPABILITY`. The example below uses `example.com/cap/tsflow`. Each grant is a JSON object. The only field is optional:

```json
{"tailnets": ["default", "lab"]}
```

Omit `tailnets`, or include `"*"`, to allow every configured tailnet id. Those ids are the ones from `TSFLOW_TAILNETS_FILE` (`default` when you use the single-tailnet environment variables). A request with no matching capability and no mapped group is `403` with `missing access grant`. `GET /api/tailnets` lists only the tailnets that grant allows. Other data routes return `403` for a tailnet the grant does not include. When a viewer is granted exactly one configured tailnet, data routes use it if `tailnet` is omitted. If several grants match, the tailnet lists are unioned. One grant that allows every tailnet allows every tailnet.

With access control on, tsflow writes an access log line naming the caller for each audit, export and policy read. Set `TSFLOW_ACCESS_LOG=all` to log every request or `off` to log none. `TSFLOW_LOG_LEVEL=debug` also logs identity per request.

A denied request always logs one line with the reason, the TCP peer (`peer=`, the `r.RemoteAddr` that trusted-proxy checks use), the raw `X-Forwarded-For` value, and in header mode whether the peer matched `TSFLOW_ACCESS_TRUSTED_PROXIES` (`trusted_proxy=`). The client IP in the request log comes from `X-Forwarded-For` only when the peer is a trusted proxy (`TSFLOW_TRUSTED_PROXIES`), so it can differ from the peer. Each peer and reason pair is logged at most once a minute, or on every request with `TSFLOW_LOG_LEVEL=debug`. Identity headers are not logged.

There are two front doors.

**tsnet.** `TSFLOW_SERVE=true` with `TSFLOW_ACCESS_CAPABILITY` set. tsflow is already a node on the tailnet. Each request calls LocalAPI WhoIs on the connection's remote address and reads that peer's capability map. You can leave `TSFLOW_ACCESS_MODE` unset. Set it to `tsnet` if you want to be explicit. `TSFLOW_SERVE` must be true for that mode.

Example grant in the tailnet policy file:

```hujson
{
  "grants": [
    {
      "src": ["group:eng"],
      "dst": ["tag:tsflow"],
      "app": {
        "example.com/cap/tsflow": [
          {"tailnets": ["default", "lab"]}
        ]
      }
    },
    {
      "src": ["group:ops"],
      "dst": ["tag:tsflow"],
      "app": {
        "example.com/cap/tsflow": [{}]
      }
    }
  ]
}
```

The empty object allows every configured tailnet. `group:ops` can see all of them. `group:eng` can see `default` and `lab`.

**Reverse proxy.** Use this when Tailscale Serve, or Caddy with the Tailscale plugin, already authenticated the viewer. Set `TSFLOW_ACCESS_MODE=header` and `TSFLOW_ACCESS_TRUSTED_PROXIES` to the proxy CIDRs. Identity headers are trusted only from those CIDRs. If the proxy dials localhost over IPv6, include `::1/128` next to `127.0.0.1/32`. tsflow then listens on `::1` as well. The same rule applies to the groups header. A client that is not in the list cannot supply `Tailscale-User-Login`, `Tailscale-User-Name`, the capability header, or the groups header. Those values are ignored, and the request is denied.

Tailscale Serve sends `Tailscale-User-Login` and `Tailscale-User-Name`. If your proxy sends identity under other names, set `TSFLOW_ACCESS_USER_HEADER` (login, for example `X-Tailscale-User`) and `TSFLOW_ACCESS_NAME_HEADER` (display name, for example `X-Tailscale-Name`). Point them at headers the proxy always overwrites, never at one a client can pass through. A custom header replaces the default for that field, and the default name is not read as a fallback. To also send capabilities, pass `--accept-app-caps` with the same capability name. Serve puts them in `Tailscale-App-Capabilities`. Override that name with `TSFLOW_ACCESS_CAPABILITY_HEADER` if your proxy uses another header.

```bash
tailscale serve --accept-app-caps=example.com/cap/tsflow --https=443 http://127.0.0.1:8080
```

```bash
TSFLOW_ACCESS_MODE=header
TSFLOW_ACCESS_CAPABILITY=example.com/cap/tsflow
TSFLOW_ACCESS_TRUSTED_PROXIES=127.0.0.1/32
```

If a local tailscaled socket is reachable, header mode calls WhoIs on the `X-Forwarded-For` peer instead of trusting the identity and capability headers. The right-most forwarded address, across every `X-Forwarded-For` line, is the peer. If that entry is not an IP address the request is denied. Set `TSFLOW_ACCESS_LOCAL_WHOIS=off` to always trust headers. Set it to `require`, or set `TSFLOW_ACCESS_TAILSCALED_SOCKET`, when a missing socket should stop startup. The default is `auto`: use WhoIs when the socket answers, and headers when it does not.

Some proxies forward identity and a groups header, and do not forward app capabilities. Set `TSFLOW_ACCESS_GROUPS_HEADER` to that header name. The proxy must always set or remove it. Tailscale Serve passes a client's custom headers through, so use a capability with Serve. Enable only the grant sources your proxy fills in. Values are comma-separated and must match the keys in the grant map exactly. Load the map from `TSFLOW_ACCESS_GROUP_GRANTS` or `TSFLOW_ACCESS_GROUP_GRANTS_FILE`, not both. The values use the same grant object as the capability. A mapped group grants access. If a request has both a capability and mapped groups, the tailnet lists are unioned.

By default every key matches groups only. Set `TSFLOW_ACCESS_EXTENDED_GRANTS=true` to turn on the login, tag, `*` and plane grants below. A key that is a login (it contains `@` and does not start with `group:`) or a tag (`tag:bot`) then also matches the caller's own login, ignoring case. A tag key matches when your proxy sends a tagged node's tag as its login, or when WhoIs reports that tag on the node. Other keys match groups only.

```json
{"group:eng": {"tailnets": ["default"]}, "group:ops": {}, "ops@example.com": {"tailnets": ["lab"]}, "tag:bot": {"tailnets": ["lab"]}}
```

The key `"*"` is an opt-in default grant for every identified person, unioned with their other grants. A person is a caller whose login contains `@`. Tagged callers never get it, and neither do callers on a plane other than the default one (below).

```json
{"*": {"tailnets": ["default"]}, "group:ops": {"tailnets": ["default", "lab"]}}
```

Some proxies serve callers from more than one source, such as a partner's tailnet, and mark those requests with a header. Set `TSFLOW_ACCESS_PLANE_HEADER` to that header so a login or group from one source cannot use another's grant. A grant with `"plane": "partner"` applies only when the header is `partner`. A grant without `plane` applies only when the header is absent. Each key belongs to one plane. Audit viewers apply to the default plane only. This needs extended grants, `TSFLOW_ACCESS_LOCAL_WHOIS=off` and no capability, and the proxy must always set or remove the header.

```json
{"group:eng": {"tailnets": ["default"]}, "partners": {"tailnets": ["lab"], "plane": "partner"}}
```

Caddy, using the Tailscale plugin for identity. `tailscale_user` is the full login and `tailscale_name` is the display name. This example admits every identified caller. To admit only some, use a capability, or have the proxy set a groups header from its own data.

```caddyfile
{
  order tailscale_auth before reverse_proxy
}

:443 {
  bind tailscale/tsflow
  tls {
    get_certificate tailscale
  }
  tailscale_auth
  reverse_proxy 127.0.0.1:8080 {
    header_up Tailscale-User-Login {http.auth.user.tailscale_user}
    header_up Tailscale-User-Name {http.auth.user.tailscale_name}
    header_up -Tailscale-App-Capabilities
    header_up -X-Tsflow-Groups
  }
}
```

```bash
TSFLOW_ACCESS_MODE=header
TSFLOW_ACCESS_TRUSTED_PROXIES=127.0.0.1/32
TSFLOW_ACCESS_GRANTS=identity
```

Caddy forwards headers it isn't told about. For every header tsflow reads, either set it with `header_up` or remove it with `header_up -Name`.

On Kubernetes, keep the Service reachable only from the proxy, and trust only that proxy's address. The default manifests in `k8s/` do not enable this. `k8s/access-example.yaml` is a starting point, with a NetworkPolicy that admits only the proxy:

```yaml
env:
  - name: TSFLOW_ACCESS_MODE
    value: header
  - name: TSFLOW_ACCESS_TRUSTED_PROXIES
    value: 100.64.0.10/32
  - name: TSFLOW_ACCESS_CAPABILITY
    value: example.com/cap/tsflow
  - name: TSFLOW_ACCESS_AUTOSCOPE
    value: user
```

Startup fails when the settings disagree. Header mode without trusted CIDRs is rejected. A capability with neither `TSFLOW_SERVE` nor header mode is rejected. A groups header without a grant map is rejected. So are a trusted range of `/0` and `TSFLOW_ACCESS_GRANTS=required` with no grant source. A trusted range wider than `/16` logs a warning.

`GET /api/whoami` returns the viewer when a grant matched. With access control off it returns `{"autoscope":"off"}`.

`TSFLOW_ACCESS_AUTOSCOPE` is `off` by default. `user` preselects devices whose user matches the viewer login. `groups` preselects devices for the mapped groups the viewer is in: `group:eng` and `eng` match tag `tag:eng`, and a mapping key that contains `@` matches devices owned by that login. This is only the initial traffic view. The filter panel has a My devices chip with Clear. Clearing it shows the full view. The API does not enforce the device filter.

#### Data Storage & Polling

| Variable | Description | Default |
|----------|-------------|---------|
| `TSFLOW_DB_PATH` | SQLite database path | `./data/tsflow.db` |
| `TSFLOW_SKIP_DB_BACKUP` | Skip the pre-migration database copy. Set `1` only when disk space is tight. | unset |
| `TSFLOW_POLL_INTERVAL` | How often to import new flow logs | `5m` |
| `TSFLOW_INITIAL_BACKFILL` | How far back to fetch logs on the first start, as `6h` or `2d` | `6h` |
| `TSFLOW_POLL_DELAY` | API backend only. Each poll fetches logs up to now minus this delay, because the logs API can publish a message a little after its logged time and a window is never re-read. Set `0` to poll up to now. S3 and GCS polling use `TSFLOW_S3_LOOKBACK` instead. | `2m` |
| `TSFLOW_GRAPH_CACHE_MB` | Memory cap, in MiB, for the cache of closed hours that the graph view reads. Each cached hour stays until a late write or retention changes it, so wide live windows only read the current hour from disk. Each hour takes about 0.5 MiB at 1k nodes, 2.3 MiB at 5k and 9 MiB at 20k, so the default holds a full day at 20k nodes. Least-recently-used hours are evicted at the cap. Unset under a container memory limit, it is at most an eighth of that limit. Set `0` to disable. | `256` |
| `TSFLOW_SQLITE_CACHE_MB` | SQLite page cache, in MiB, of the one writer connection. Each import upserts into the node_pairs indexes, so on a large database a small cache turns most rows into disk reads. It grows only as pages are read, up to the cap. Unset under a container memory limit, it is at most a quarter of that limit. Read connections keep about 40 MiB each. | `1024` |
| `TSFLOW_SQLITE_MMAP_MB` | SQLite `mmap_size`, in MiB, for every connection. Mapped pages are the OS page cache, shared by all connections, so this is not multiplied per connection. Set `0` to disable. | `1024` |
| `TSFLOW_RETENTION` | How long to keep flow data, as `720h` or `30d`. At least `1h`. Set `0` to disable cleanup. | `720h` |
| `TSFLOW_MINUTE_RETENTION` | Keep per-minute pair data for this long and only hourly rollups before that. See [docs/tiered-retention.md](docs/tiered-retention.md). | off |
| `TSFLOW_FLOW_BACKEND` | Flow backend: `api`, `s3`, or `gcs` | `api` |
| `TSFLOW_S3_AUTH` | `static`, `aws_default`, or `gcs_adc` | `static` |
| `TSFLOW_S3_ROLE_ARN` | Optional role to assume when auth is `aws_default`. With a web identity token file this is `AssumeRoleWithWebIdentity`. | - |
| `TSFLOW_S3_WEB_IDENTITY_TOKEN_FILE` | OIDC token file used to assume `TSFLOW_S3_ROLE_ARN`. A tailnets entry can set its own file. | - |
| `TSFLOW_S3_BUCKET` | Bucket containing exported flow logs. Required for `gcs`, `aws_default`, and AWS or Google Cloud Storage endpoints. | `tailscale-logs` for self-hosted S3 |
| `TSFLOW_S3_PREFIX` | Object prefix for network flow objects | `network/` |
| `TSFLOW_S3_ENDPOINT` | S3-compatible endpoint URL | - |
| `TSFLOW_S3_REGION` | S3 region. `aws_default` uses the SDK region. | `garage` |
| `TSFLOW_S3_ACCESS_KEY_ID` | S3 access key ID | - |
| `TSFLOW_S3_SECRET_ACCESS_KEY` | S3 secret access key | - |
| `TSFLOW_S3_PATH_STYLE` | Path-style bucket addressing | `true`, `false` with `aws_default` |
| `TSFLOW_S3_LOOKBACK` | Object-store listing overlap for late objects | `15m` |
| `TSFLOW_S3_MAX_OBJECTS_PER_POLL` | Max objects imported per poll cycle. While a larger backlog is pending, the next cycle starts right away, one tailnet at a time. | `500` |

The older S3 names still work when the `TSFLOW_S3_*` name is unset: `TAILSCALE_LOGS_S3_*`, `AWS_ENDPOINT_URL`, `AWS_REGION`, `AWS_DEFAULT_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and lower-case `endpoint` and `region`. With no backend set, an endpoint plus keys still means `s3`. Every variable also accepts a `VITE_` prefix. See [docs/environment.md](docs/environment.md#older-names-that-still-work).

### Data Storage

TSFlow stores per-minute flow aggregates in SQLite with a rolling retention window (default 30 days). tsflow creates new data directories and database files readable only by the user running it. Charts over wider windows use query-time bucketing — no data loss from pre-aggregation. When `TSFLOW_FLOW_BACKEND=s3`, TSFlow imports immutable `network/YYYY/MM/DD/*.ndjson`, `*.ndjson.zst`, `*.ndjson.zstd`, `*.ndjson.gz`, or `*.ndjson.gzip` objects from S3-compatible storage and tracks ingested object keys so repeated polling does not double count traffic.

#### Missing data

While a backlog replays, the newest data is stored before the middle is filled. `GET /api/poller/status` and each tailnet's `poller` in `GET /api/tailnets` and `list_tailnets` report `cursor`, `pendingObjects`, and `unfilled`, the `start` and `end` of the time whose logs are not all ingested. `unfilled` also covers time after the last successful poll once ingest is more than 30 minutes behind (or twice the poll interval, if longer). The UI shows "Backlog replaying" and keeps reloading that part of the timeline.

Every MCP flow tool that takes a window adds `dataStart`, `dataEnd`, and `complete` to its result. `complete` is false when the window starts before the stored data, overlaps `unfilled`, or nothing is stored, and `incompleteReason` says why. The few minutes of normal ingest delay before now do not count.

### Ranked talkers and pairs

`GET /api/analytics/talkers` and `GET /api/analytics/pairs` return JSON rankings for a time window. The Analytics page's Top Talkers and Top Pairs tables use them, for the page's window and traffic-type filter, with previous and next pages, a bytes or flows sort, and a search box. Clicking a device name opens it on the traffic graph over the same window. The `/api/stats/top-talkers` and `/api/stats/top-pairs` routes stay for API callers.

`start` and `end` are RFC3339. `limit` defaults to 20 and stops at 200. `offset` defaults to 0. `sort` is `bytes` (total volume, the default) or `flows`. On a single-tailnet install the `tailnet` parameter can be omitted. With several tailnets, pass the same id the other data routes use. Optional `q` narrows both rankings before paging, with the traffic graph's text search rules (not CIDR or `port:`): `tag:x`, `ip:x`, `user@x` for the owner login (including the creator login recorded for a tagged device), or a case-insensitive substring of a device name, owner email, address, or tag. A pair matches when either end does.

A talker is one device. The row has `nodeId`, `hostname`, `owner`, `txBytes`, `rxBytes`, `totalBytes`, and `flowCount`. `nodeId` is the canonical device id, and rows stored under another id for the same device (a legacy numeric id or an address) are merged into it on the page. `hostname` and `owner` come from the device list, falling back to the stored flow-log name; `127.3.3.40` is labeled `DERP relay`. A pair row has `srcNodeId`, `srcHostname`, `srcOwner`, `dstNodeId`, `dstHostname`, `dstOwner`, the same byte fields, and `flowCount`. Physical (WireGuard transport) traffic is left out unless `trafficTypes` includes `physical`. Rows are ordered by the sort field descending, then by id. `metadata.hasMore` is true when a later page exists.

An hour that sits fully inside the window is read from the hourly rollup (`node_pair_hours`). The partial hour at each end is read from minute rows in `node_pairs`. When no hour is rolled up yet, the read uses minute rows. An empty window returns an empty list. Optional `trafficTypes` uses the same values as the other stats routes (`virtual`, `subnet`, `exit`, `physical`).

### New connections

`GET /api/analytics/new-pairs` lists directed pairs that appear in the selected window and do not appear in the lookback immediately before it. `lookback` defaults to `7d`. It also accepts `24h`, `30d`, or any duration from `1h` through `90d`. `limit`, `offset`, `start`, `end`, `tailnet`, and `trafficTypes` match the ranked pair route. Rows are ordered by first seen, newest first, then by volume. Rows stored under a device's address or older id count as that device. There is no alert. The MCP `new_connections` tool reads this route, and the Me tab shows new connections for your own devices. There's no separate New tab anymore; old `/new` links open Analytics with the same query string.

`metadata.lookbackStart` is where the lookback begins. `metadata.dataStart` is the earliest stored minute and is left out when nothing is stored. `metadata.lookbackComplete` is false when stored data starts after `lookbackStart` or the lookback overlaps time that is not ingested yet. A pair last seen in the missing time then shows up as new, and the page says so.

Physical traffic is left out unless `trafficTypes` includes `physical`. A DERP address is labeled `DERP relay`. Complete hours are read from `node_pair_hours`.

### Device timeline

`GET /api/analytics/device-timeline` returns one device's bytes over time, split into `virtual`, `subnet`, and `exit`, plus one page of its peers. Pass `node` (the stored device id). `limit` and `offset` page the peers, not the time buckets. Windows of two hours or less use one-minute buckets. Longer windows use hourly buckets, and complete hours are read from `node_pair_hours`.

`physical` is omitted unless `trafficTypes` includes it. Each bucket includes `seconds`, the part of the bucket inside the query window. A DERP peer is labeled `DERP relay`. Selecting a device on the traffic graph opens the same timeline.

### Me

`GET /api/analytics/me` is the signed-in viewer's devices, traffic, per-device timelines, top peers, and new connections. The login is the request identity from WhoIs or the trusted proxy headers. No request parameter sets it. `me=1` on the talker, pair, new-pair, and device-timeline routes uses that same login and compares it in full, including a tagged device's creator login. On the talker and pair routes, `q` then narrows the viewer's own devices. Devices are listed busiest first. Top peers leave out the viewer's own devices and peers with no bytes. New connections leave out a device talking to itself, but keep one between two of the viewer's devices. The response `metadata` carries the same `lookbackStart`, `dataStart`, and `lookbackComplete` fields as `/api/analytics/new-pairs` for `newPairs`. Without a login the route is unauthorized, and the Me tab is not shown. When a login is known, `/` opens Me unless the address has query parameters or the viewer already chose another tab. On a first visit, a viewer who owns no devices on the tailnet stays on Traffic. That choice is stored in `tsflow-last-tab`.

### Configuration audit logs

Off by default. `TSFLOW_AUDIT_ENABLED=true` keeps a searchable copy of Tailscale's configuration audit log (logins, device approvals, tag and route changes, policy file edits, keys, settings) from a log-streaming bucket or the API. It adds an Audit tab with category filters, an activity chart, policy file diffs, key and settings overviews, device summaries, CSV and NDJSON export, a per-user page that answers "when did this person last log in?", links between audit events and flows, and the MCP tools `audit_search`, `audit_overview`, `device_audit` and `user_last_login`. Only logins and groups in `TSFLOW_AUDIT_VIEWERS` can read it. It needs access control, unless `TSFLOW_AUDIT_VIEWERS=*` opens it to everyone. See [docs/audit-logs.md](docs/audit-logs.md).

### MCP server

`TSFLOW_MCP_ENABLED=true` serves a read-only [Model Context Protocol](https://modelcontextprotocol.io) endpoint at `/mcp` on the same HTTP server as the UI, so Claude, Cursor and other MCP clients can ask questions about your flow data. The route is absent when the variable is unset. It uses streamable HTTP and the same access middleware as `/api`: trusted-proxy and WhoIs identity, then the capability or group grant and its optional tailnet allowlist. A viewer cannot query a tailnet outside that allowlist. There is no separate MCP credential.

#### Turn it on

Add the variable to the container you already run:

```bash
docker run -d \
  --name tsflow \
  -p 127.0.0.1:8080:8080 \
  -v tsflow_data:/app/data \
  -e TAILSCALE_OAUTH_CLIENT_ID=your-client-id \
  -e TAILSCALE_OAUTH_CLIENT_SECRET=your-client-secret \
  -e TSFLOW_MCP_ENABLED=true \
  ghcr.io/rajsinghtech/tsflow:latest
```

The endpoint is then `http://localhost:8080/mcp`. With `TSFLOW_SERVE=true` it is `https://<TSFLOW_HOSTNAME>.<your-tailnet>.ts.net/mcp`. With header access on, use the trusted proxy's URL so the proxy sets the identity headers. A client should never send `Tailscale-User-Login` itself.

On Kubernetes (the repository has manifests, not a Helm chart), set it on the container:

```yaml
env:
  - name: TSFLOW_MCP_ENABLED
    value: "true"
```

`k8s/deployment.yaml` leaves it `false`. `k8s/access-example.yaml` shows it next to the access settings. Keep the Service reachable only from the tailnet or the trusted proxy.

#### Connect a client

The examples use `https://tsflow.example.ts.net/mcp`. Swap in your own URL.

Claude Code:

```bash
claude mcp add --transport http tsflow https://tsflow.example.ts.net/mcp
```

Or commit it to a project's `.mcp.json`:

```json
{
  "mcpServers": {
    "tsflow": {
      "type": "http",
      "url": "https://tsflow.example.ts.net/mcp"
    }
  }
}
```

Cursor, in `~/.cursor/mcp.json` or a project's `.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "tsflow": {
      "url": "https://tsflow.example.ts.net/mcp"
    }
  }
}
```

Claude Desktop's `claude_desktop_config.json` only starts local servers, so bridge to the URL with [`mcp-remote`](https://www.npmjs.com/package/mcp-remote) (needs Node 18 or newer):

```json
{
  "mcpServers": {
    "tsflow": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "https://tsflow.example.ts.net/mcp"]
    }
  }
}
```

Claude's "Add custom connector" setting connects from Anthropic's cloud rather than from your machine, so it can't reach a tsflow that only listens on your tailnet or on localhost. Use the bridge above instead.

#### Tools

| Tool | Answers |
| --- | --- |
| `whoami` | Who the tools run as: login, groups, permitted tailnets, and what `scope=mine` keeps |
| `list_tailnets` | Which tailnets you can query, with poller status |
| `search_devices` | Find devices by name, hostname, IP, tag, or owner login, in one tailnet or across all permitted tailnets |
| `get_device` | One device by id, name, or IP, with tags and owner |
| `top_talkers` | Busiest devices over a window, by bytes or flows |
| `top_pairs` | Busiest device pairs over a window |
| `flows_between` | Bytes, protocols, and ports between two devices, IPs, or CIDRs |
| `device_peers` | Who one device or flow address talks to most |
| `device_timeline` | One device's or flow address's bytes over time, split by traffic type |
| `new_connections` | Pairs first seen in the window and absent from the lookback before it, with bytes and first-seen time |
| `stats_overview` | Network-wide protocol, traffic-type, flow, and pair totals |
| `audit_search` | Configuration audit log search (only with audit logs on and for audit viewers) |
| `audit_overview` | Audit totals by category, busiest times, policy edits, keys and settings (same condition) |
| `device_audit` | One device's audit summary and recent events (same condition) |
| `user_last_login` | A user's last device, console and web logins (same condition) |

Every tool is marked read-only and reads stored rollups. `start` and `end` take RFC3339 (`2026-01-02T15:04:05Z`) or a time relative to now (`now-2h`, `2h ago`, `last 24h`, `last week`). Windows default to the last hour and stop at 7 days. `lookback` takes durations like `24h`, `3d`, or `1w`, up to 7 days. Lists default to 20 rows, stop at 100 per page, and page with `offset` up to 1000. Physical transport is excluded unless `trafficTypes` includes `physical`. DERP relays are labeled `DERP relay`. Pass `tailnet` when more than one tailnet is configured.

`flows_between`, `device_peers` and `device_timeline` also accept endpoints that exist only in flows, such as a subnet address or a node id from `top_talkers`, when the view is unscoped. A hostname that matches nothing is an error. A CIDR in `flows_between` covers up to 64 devices or addresses. `portsTruncated` marks a flow whose `ports` list is incomplete: only the 20 busiest ports per pair are kept. `device_timeline` uses one-minute buckets up to 2 hours and hourly buckets beyond, and `bucketSeconds` reports the size used. `new_connections` lists the newest pairs first.

`top_talkers`, `top_pairs`, `flows_between` and `device_peers` take `port`, `tag` and `user` filters, and `new_connections` takes `tag` and `user`. `tag` and `user` match a device's tag or owner login exactly, ignoring case. `user` alone covers only untagged devices, since a tagged device's login is just whoever registered it; with `tag`, `user` narrows to the tagged devices that login registered. A pair or flow matches when either end does; `device_peers` filters the peers. `port` keeps only traffic on that service port, and byte counts cover that port alone. Flows are not counted per port, so `flowCount` is then an upper bound and `sort=flows` is refused. Ports have no index, so keep port queries to short windows on busy tailnets; a query matching too many pairs is refused. A port outside a pair's 20 busiest in a minute can be missed, and anonymized exit traffic has no ports, which `warning` points out when such traffic exists in the window.

`search_devices` with `allTailnets: true` searches every tailnet the caller is granted and names each device's `tailnet`. A tailnet whose devices could not be listed appears in `unavailableTailnets`.

Identity autoscope is only the initial device view, the same way the UI starts. Device tools take `scope`: `mine` or `all`. When autoscope is `user` or `groups`, the default is `mine` and results match that filter. `scope=all` clears it and returns every device in the permitted tailnets. `list_tailnets` and `stats_overview` stay tailnet-wide, matching the REST routes.

Things to ask once it's connected: "what were the top talkers in the last 2h?", "who has db-01 been talking to today?", "any new connections since this morning?"

#### Security notes

- MCP is off by default. With it off, `/mcp` doesn't exist.
- The tools can't change anything in tsflow or Tailscale, and no tool returns credentials or API keys.
- With access control off, anyone who can reach `/mcp` can read every tailnet's flow data, the same as the UI. Keep tsflow on your tailnet or bound to localhost, as in the example above.
- With access control on, MCP uses the same identity, grants, and tailnet allowlists as `/api`. A viewer can't query a tailnet they aren't granted.
- `scope=mine` is a convenience view, not a boundary. `scope=all` and the REST API show every device in the tailnets a viewer is granted. To keep people apart, give them different tailnet grants.
- `/mcp` has its own rate limit of 100 requests a minute per client address. Over the limit it returns `429` with `Retry-After`. Behind a proxy, set `TSFLOW_TRUSTED_PROXIES` so the limit counts the real client and not the proxy.
- Whatever a tool returns (hostnames, owner logins, tags, traffic volumes) goes to the model your client uses. Device names and tags come from your tailnet, so treat them as untrusted text.
- The health port used with `TSFLOW_SERVE` does not expose `/mcp`.

Raw flow-log endpoints are deprecated because raw events are not retained: use `/api/flow-logs/aggregated` for historical traffic. Add `trafficTypes` to limit it to some types, or `graph=auto` to get a grouped graph for large tailnets (see [docs/large-graphs.md](docs/large-graphs.md#grouping-on-the-server)). The legacy `/api/flow-logs` and `/api/devices/:deviceId/flows` routes return `410 Gone` with the replacement endpoint.

Mount a volume to persist data: `-v tsflow_data:/app/data`

### Prometheus metrics

`TSFLOW_METRICS_ADDR=:9090` serves Prometheus metrics at `http://<host>:9090/metrics`. It's off unless set. The listener is separate from the UI and only answers `/metrics`, so it's never behind access control and never on the tailnet in tsnet mode. You get poller freshness and errors per tailnet, ingest counts, database size, startup and counter-rebuild timings, HTTP latency by route, MCP tool calls, and the Go runtime and process metrics. The full list and some alert examples are in [docs/metrics.md](docs/metrics.md).

`TSFLOW_METRICS_TRAFFIC=true` adds traffic: bytes, packets and flows by traffic type and protocol, plus the last 15 minutes by tag, user and port, each folded to the top 20 and `other`. `TSFLOW_METRICS_TOP_TALKERS=20` lists the top 20 devices. Both are off by default, and nothing is labeled per device unless you ask for top talkers, so the series count stays flat at 20,000 devices.

There's a Grafana dashboard for all of it at [`k8s/monitoring/tsflow-dashboard.json`](k8s/monitoring/tsflow-dashboard.json), with a sidecar ConfigMap and example alert rules next to it. Import steps are in [docs/metrics.md](docs/metrics.md#grafana-dashboard).

### Upgrading from 1.7

1.8 changes several defaults to be safer.

- The binary listens on `127.0.0.1`. If other hosts reach it directly, set `TSFLOW_LISTEN_ADDR=0.0.0.0` or a specific address. The container image is unchanged.
- With access control off, requests for a hostname outside the defaults in [Network exposure](#network-exposure) get `421`. Add your hostname to `TSFLOW_ALLOWED_HOSTS`.
- `TSFLOW_FUNNEL=true` stops startup. Remove it.
- `ENVIRONMENT` defaults to `production`, so loopback origins on other ports can no longer call the API cross-origin. List them in `ALLOWED_CORS_ORIGINS`, which accepts only exact origins.
- Unknown command-line arguments are an error.
- `docker-compose.yml` publishes on loopback only and no longer builds from source. `k8s/deployment.yaml` now runs with a restricted security context and asks for more memory.
- Audit logs need access control. With it off, set `TSFLOW_AUDIT_VIEWERS=*` to keep serving them to everyone. A viewer list without access control stops startup.
- `TSFLOW_ACCESS_GRANTS=required` now turns access control on. Remove it if you didn't mean to use access control.
- `TSFLOW_ACCESS_GRANTS=identity` with a grant map that limits tailnets stops startup. Switch to `required` or remove the limits.
- `TSFLOW_ACCESS_TRUSTED_PROXIES` refuses `0.0.0.0/0` and `::/0`.
- Boolean settings such as `TSFLOW_SERVE` accept only `true`, `false`, `1`, `0`, `t` or `f`.
- With access control on, `TSFLOW_METRICS_ADDR` can't share `PORT`. Use another port. A bare port such as `9090` now listens on the same address as tsflow; write `:9090` for every interface.
- With access control on, `TSFLOW_ACCESS_LOG` defaults to `sensitive`. Set `off` to keep it off.
- `TAILSCALE_API_URL` and `api_url` must use `https` unless they point at localhost.
- tsnet mode with an OAuth secret requires `TSFLOW_TAGS` at startup, and only one of `TS_AUTHKEY`, `TS_CLIENT_SECRET` and `TS_CLIENT_ID` may be set.
- S3 and GCS installs now keep 30 days of flow data by default. If that default would delete data an earlier release stored from S3 or GCS, the first start stops and asks you to set `TSFLOW_RETENTION`: `720h` accepts the default and `0` keeps everything.
- `TSFLOW_RETENTION` and per-tailnet `retention` must be at least `1h`, or `0`.
- `gcs`, `aws_default`, and static keys for AWS or Google Cloud Storage endpoints require a bucket name. Set `TSFLOW_S3_BUCKET` or `bucket` on each entry.
- Two tailnets reading flow or audit logs from the same bucket and prefix stop startup. Give each its own prefix.

### Upgrading from 1.6

Apart from the changes listed under [Upgrading from 1.7](#upgrading-from-17), your 1.6 config works as is. A table test in `backend/internal/config` runs every 1.6.2 config shape against the current loader. With no `TSFLOW_TAILNETS_FILE`, the single-tailnet variables work as before and the data is stored as tailnet `default`. MCP, access control, several tailnets and the health port stay off until you set them.

On first start tsflow migrates the database. It writes a backup first (see below), tags your existing rows as tailnet `default`, and builds the hourly rollups. Old data stays visible and S3 objects that were already imported aren't read again.

Things that behave a bit differently:

- Physical traffic (the underlay, including DERP) is left out of totals unless you pick it in the traffic filter or pass `trafficTypes=physical`. Totals can look lower than in 1.6.
- `/api/network-logs` serves at most 30 minutes per request and returns `410` for longer windows. `limit` defaults to 1000 and caps at 5000. Use the stats and analytics routes for longer ranges.
- Device `id` in API responses is the stable node id (`n...`) instead of the numeric id. Numeric ids still work in queries.
- The rate limit (100 requests a minute) is keyed by the TCP peer. 1.6 trusted `X-Forwarded-For` from anyone. Behind a reverse proxy, set `TSFLOW_TRUSTED_PROXIES` to the proxy address so each client gets its own limit again.
- In development mode, CORS only allows loopback origins unless `ALLOWED_CORS_ORIGINS` is set. It no longer echoes any origin.
- API polls stop 2 minutes behind now (`TSFLOW_POLL_DELAY`), so late log messages aren't missed. The newest 2 minutes show up one poll later.

### Rolling back to the previous release

Before going back to 1.7, rewrite day counts such as `30d` in `TSFLOW_RETENTION` and `TSFLOW_INITIAL_BACKFILL` as hours (`720h`). 1.7 refuses to start with them.

This release changes the SQLite schema. Before it does, startup writes a full copy of the database beside the live file. For `/app/data/tsflow.db` the copy is `/app/data/tsflow.db.pre-tailnet`. The log names that path. The copy needs about as much free disk as the database file, on top of the temporary space the migration uses while it rewrites tables.

The previous release cannot write the migrated file. Its inserts target the old primary keys, and it reads the poll cursor from `poll_state.id = 1`, which the new schema does not have. To run that release again:

1. Stop tsflow.
2. Replace the live database with the backup. For the path above, move `tsflow.db.pre-tailnet` to `tsflow.db`.
3. Delete `tsflow.db-wal` and `tsflow.db-shm` if they exist, so the restored file is not opened with a write-ahead log from the new process.
4. Start the previous release.

Rows saved after the upgrade are not in the backup. If startup cannot write the copy, it stops before changing the schema. Set `TSFLOW_SKIP_DB_BACKUP=1` to migrate without a rollback copy. The log says when that happens. Keep a backup of your own if you still want a way back.

## Development

### Setup

You need Go (see `backend/go.mod`) and Node 22 or newer. The frontend build fails on Node 20.

```bash
git clone https://github.com/rajsinghtech/tsflow.git
cd tsflow

# Install dependencies
cd frontend && npm install && cd ..
cd backend && go mod download && cd ..
```

### Development Mode

Run backend and frontend separately for hot reload:

```bash
# Terminal 1: Backend (no embedded frontend)
make dev-backend

# Terminal 2: Frontend with Vite dev server
make dev-frontend
```

Put your settings in `.env` at the repository root. The frontend runs on `http://localhost:3000` and proxies `/api` to backend on `:8080`.

### Production Build

```bash
make build
./backend/tsflow
```

This builds the SvelteKit frontend and embeds it in the Go binary.

## Deployment

### Docker Compose

```yaml
services:
  tsflow:
    image: ghcr.io/rajsinghtech/tsflow:latest
    ports:
      - "127.0.0.1:8080:8080"
    environment:
      - TAILSCALE_OAUTH_CLIENT_ID=${TAILSCALE_OAUTH_CLIENT_ID}
      - TAILSCALE_OAUTH_CLIENT_SECRET=${TAILSCALE_OAUTH_CLIENT_SECRET}
    volumes:
      - tsflow_data:/app/data
    restart: unless-stopped

volumes:
  tsflow_data:
```

### Kubernetes

For a new install, remove `httproute.yaml` and `secret.yaml` from `k8s/kustomization.yaml`, raise the 1Gi claim in `k8s/pvc.yaml` (10Gi is a reasonable start), and create the Secret yourself:

```bash
kubectl create secret generic tsflow \
  --from-literal=TAILSCALE_OAUTH_CLIENT_ID=your-client-id \
  --from-literal=TAILSCALE_OAUTH_CLIENT_SECRET=your-client-secret
kubectl apply -k k8s
kubectl port-forward svc/tsflow 8080:80
```

Open `http://localhost:8080`. The manifests run tsflow as a non-root user with a read-only root filesystem and a 2Gi memory limit. Raise the limit for a busy tailnet.

Any pod in the cluster can reach the Service. Before exposing it further, turn on access control as in `k8s/access-example.yaml`, or publish it only on your tailnet, for example with the Tailscale Kubernetes operator.

`k8s/kustomization.yaml` still lists `httproute.yaml` and `secret.yaml` so that existing installs keep them. To use the template, export the variables it references and expand it with `envsubst` (from gettext):

```bash
cd k8s
kubectl kustomize . | envsubst | kubectl apply -f -
```

Do not apply the template unchanged: Kubernetes does not expand shell-style environment variables in manifests.

## Changelog

See [CHANGELOG.md](CHANGELOG.md).

## Star History

[![Star History Chart](https://api.star-history.com/svg?repos=rajsinghtech/tsflow&type=Date)](https://star-history.com/#rajsinghtech/tsflow&Date)

## License

MIT

---

Built with ❤️ for the Tailscale community
