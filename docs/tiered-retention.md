# Tiered retention

Per-minute rows for every pair of devices take most of the database. Tiered retention keeps those rows for a short recent window and keeps hourly rollups for the rest of `TSFLOW_RETENTION`. It is off by default.

```bash
TSFLOW_RETENTION=720h
TSFLOW_MINUTE_RETENTION=12h
```

- `TSFLOW_MINUTE_RETENTION` takes a Go duration (`12h`) or whole days (`2d`). The minimum is `1h`, and it must be shorter than `TSFLOW_RETENTION`. `0` or unset turns it off. With `TSFLOW_RETENTION=0` hourly rollups are kept forever.
- A tailnets file entry can set `minute_retention` to override it, or `minute_retention: 0` to opt out. An entry whose own `retention` is not longer than the shared `TSFLOW_MINUTE_RETENTION` is not tiered.

## What is kept

After each successful cleanup, at startup and hourly, a background pass deletes the per-minute pair rows (`node_pairs` and `bandwidth_by_node`) of whole hours older than the minute window. Their hourly rollups stay. The network-wide `bandwidth` and `traffic_stats` tables hold one row per minute and are kept as they are.

Only hours that are already rolled up are compacted, so minutes inside a backlog that is still replaying are kept. Late flows for a compacted hour are added to its hourly rollup. A database with rollups from very old releases, whose protocol totals still depend on minute rows, is not compacted and logs why.

SQLite reuses the freed space for new data. The file itself does not shrink.

## Reading older data

A query that reaches into the hourly-only span is answered from hourly rollups. Ends of the window inside that span move out to whole hours, so a 10:15–10:45 query returns 10:00–11:00. Charts over such a window use buckets of at least an hour.

- `GET /api/flow-logs/range` adds `hourlyUntil`.
- REST data routes add `hourlyOnly` to `metadata` (at the top level for `/api/stats/node/:id`). It holds `until`, `requestedStart`, `requestedEnd`, the `start` and `end` actually covered, and a `note`. `metadata.start` and `metadata.end` are the covered window.
- Windowed MCP tools add the same `hourlyOnly` object. `complete` keeps its meaning: hourly data counts as complete.
- New connections compare against a lookback that ends where the widened window starts.
- The UI marks such windows "Hourly data only" and names the span shown.

## Turning it off and rolling back

The boundary is stored in the database. After turning the option off, or raising the minute window, hours already compacted stay hourly and remain readable until retention removes them.

Builds from before tiered retention do not know that boundary:

- They ignore `TSFLOW_MINUTE_RETENTION` and refuse to start when a tailnets file uses `minute_retention`. Remove that field first.
- They still answer whole hours before `hourlyUntil` from rollups, but short windows and the partial hours at a window's edges come back empty or short, with no `hourlyOnly` notice. They report the stored range as starting at `hourlyUntil`.
- Each of their cleanup passes deletes the oldest compacted hour early.
- A trigger in the database keeps the names and owners of devices that only hourly rows mention, which their cleanup would otherwise delete.
- If you raised `TSFLOW_RETENTION` for tiering, lower it again in the same change. An older build keeps per-minute rows for the whole period.

The remaining hourly rollups come back when you upgrade again. To roll back without a gap, turn tiered retention off and wait until retention has removed the compacted hours.
