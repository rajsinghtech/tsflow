import type { NetworkLog, PortStat, TrafficEntry, TrafficType } from '#lib/types';
import { extractIP, extractPort } from '#lib/utils/ip-utils';
import { portMatches, type PortQuery } from '#lib/utils/search-query';
import { getProtocolName } from '#lib/utils/protocol';
import type { SortDirection } from './log-sort';

// Rows rendered at once. Filtering, sorting and totals cover every row.
export const MAX_VISIBLE_ROWS = 500;

export type SortField = 'logged' | 'txBytes' | 'rxBytes' | 'trafficType' | 'protocol';

// One row of the Network Logs table: a single pair in one traffic type.
export interface LogRow {
	logged: string;
	src: string;
	dst: string;
	// Endpoints resolved the way graph nodes identify them.
	srcKey: string;
	dstKey: string;
	protocol: string;
	txBytes: number;
	rxBytes: number;
	trafficType: TrafficType;
	// Service ports seen in either direction of the pair.
	ports: PortStat[];
}

function rowPorts(t: TrafficEntry): PortStat[] {
	const own = t.ports || [];
	const peer = t.peerPorts || [];
	if (own.length > 0 || peer.length > 0) return peer.length > 0 ? [...own, ...peer] : own;
	const port = extractPort(t.dst);
	return port === null ? [] : [{ port, proto: t.proto || 0, bytes: t.txBytes || 0 }];
}

const TRAFFIC_LISTS: [TrafficType, (log: NetworkLog) => TrafficEntry[] | undefined][] = [
	['virtual', (log) => log.virtualTraffic],
	['exit', (log) => log.exitTraffic],
	['subnet', (log) => log.subnetTraffic],
	['physical', (log) => log.physicalTraffic]
];

// flattenLogs turns per-source log groups into one row per pair. Rows that
// share a time keep the busiest first, the order the API returns them in, so
// a capped table shows the largest flows.
export function flattenLogs(logs: NetworkLog[], resolve: (address: string) => string = extractIP): LogRow[] {
	const keys = new Map<string, string>();
	const keyOf = (address: string) => {
		let key = keys.get(address);
		if (key === undefined) {
			key = resolve(address);
			keys.set(address, key);
		}
		return key;
	};

	const rows: LogRow[] = [];
	for (const log of logs) {
		for (const [trafficType, list] of TRAFFIC_LISTS) {
			for (const t of list(log) || []) {
				// Same pair as a forward row that shows both directions.
				if (t.mirror) continue;
				rows.push({
					logged: log.logged,
					src: t.src,
					dst: t.dst,
					srcKey: keyOf(t.src),
					dstKey: keyOf(t.dst),
					protocol: getProtocolName(t.proto || 0),
					txBytes: t.txBytes || 0,
					rxBytes: t.rxBytes || 0,
					trafficType,
					ports: rowPorts(t)
				});
			}
		}
	}
	return rows.sort((a, b) => b.txBytes + b.rxBytes - (a.txBytes + a.rxBytes));
}

// nodeKeys is every endpoint key that names one of these graph nodes.
// Nodes without an address (unresolved ids, the exit "internet" endpoint)
// are only reachable by id.
export function nodeKeys(nodes: readonly { id: string; ips?: string[] }[]): Set<string> {
	const keys = new Set<string>();
	for (const node of nodes) {
		keys.add(node.id);
		for (const ip of node.ips || []) keys.add(ip);
	}
	return keys;
}

export interface LogFilter {
	// Only these types are kept. Empty keeps none, as on the graph.
	trafficTypes: readonly TrafficType[];
	// Keep rows touching one of these endpoints. Null keeps every row.
	touching?: ReadonlySet<string> | null;
	// Keep rows between these two endpoints, in either direction.
	between?: { source: ReadonlySet<string>; target: ReadonlySet<string> } | null;
	// Keep rows that used one of these ports.
	ports?: PortQuery | null;
}

export function filterRows(rows: readonly LogRow[], filter: LogFilter): LogRow[] {
	const types = new Set(filter.trafficTypes);
	const { touching, between, ports } = filter;
	return rows.filter((row) => {
		if (!types.has(row.trafficType)) return false;
		if (ports && !portMatches(ports, row.ports.map((stat) => stat.port))) return false;
		if (touching && !touching.has(row.srcKey) && !touching.has(row.dstKey)) return false;
		if (between) {
			const forward = between.source.has(row.srcKey) && between.target.has(row.dstKey);
			const reverse = between.target.has(row.srcKey) && between.source.has(row.dstKey);
			if (!forward && !reverse) return false;
		}
		return true;
	});
}

export function sortRows(rows: LogRow[], field: SortField, dir: SortDirection): LogRow[] {
	if (field === 'logged' && dir === 'desc') return rows;
	const mul = dir === 'desc' ? -1 : 1;
	switch (field) {
		case 'logged': {
			const times = new Map<string, number>();
			const timeOf = (value: string) => {
				let time = times.get(value);
				if (time === undefined) {
					time = new Date(value).getTime();
					times.set(value, time);
				}
				return time;
			};
			return [...rows].sort((a, b) => mul * (timeOf(a.logged) - timeOf(b.logged)));
		}
		case 'txBytes':
			return [...rows].sort((a, b) => mul * (a.txBytes - b.txBytes));
		case 'rxBytes':
			return [...rows].sort((a, b) => mul * (a.rxBytes - b.rxBytes));
		case 'trafficType':
			return [...rows].sort((a, b) => mul * a.trafficType.localeCompare(b.trafficType));
		case 'protocol':
			return [...rows].sort((a, b) => mul * a.protocol.localeCompare(b.protocol));
		default: {
			const unhandled: never = field;
			return unhandled;
		}
	}
}

export function summarizeRows(rows: readonly LogRow[]): { count: number; totalTx: number; totalRx: number } {
	let totalTx = 0;
	let totalRx = 0;
	for (const row of rows) {
		totalTx += row.txBytes;
		totalRx += row.rxBytes;
	}
	return { count: rows.length, totalTx, totalRx };
}

export function rowCountLabel(shown: number, total: number): string {
	return `${shown.toLocaleString()} of ${total.toLocaleString()} ${total === 1 ? 'entry' : 'entries'}`;
}

// portList merges both directions into "tcp/443 tcp/22", busiest first.
function portList(ports: readonly PortStat[]): string {
	const totals = new Map<string, number>();
	for (const stat of ports) {
		if (stat.port <= 0) continue;
		const name = getProtocolName(stat.proto);
		const key = `${name === 'other' ? stat.proto : name}/${stat.port}`;
		totals.set(key, (totals.get(key) ?? 0) + (stat.bytes || 0));
	}
	return [...totals.entries()]
		.sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
		.map(([key]) => key)
		.join(' ');
}

// portSummary is the table's short form: the busiest ports, then a count.
export function portSummary(ports: readonly PortStat[], max = 3): { short: string; full: string } {
	const full = portList(ports);
	if (!full) return { short: '', full };
	const all = [...new Set(full.split(' ').map((entry) => entry.slice(entry.indexOf('/') + 1)))];
	const short = all.slice(0, max).join(', ') + (all.length > max ? ` +${all.length - max}` : '');
	return { short, full };
}
