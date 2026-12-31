import { describe, expect, it } from 'vitest';
import type { NetworkLog, TrafficEntry } from '#lib/types';
import { filterRows, flattenLogs, nodeKeys, portSummary, rowCountLabel, sortRows, summarizeRows } from './log-rows';

function entry(src: string, dst: string, txBytes: number, extra: Partial<TrafficEntry> = {}): TrafficEntry {
	return { proto: 6, src, dst, txBytes, rxBytes: 0, txPkts: 1, ...extra };
}

function log(nodeId: string, virtualTraffic: TrafficEntry[], extra: Partial<NetworkLog> = {}): NetworkLog {
	return {
		logged: '2026-10-25T19:00:00Z',
		nodeId,
		start: '2026-10-25T17:00:00Z',
		end: '2026-10-25T19:00:00Z',
		virtualTraffic,
		subnetTraffic: [],
		physicalTraffic: [],
		...extra
	};
}

describe('log rows', () => {
	const logs = [
		log('a', [entry('a', 'b', 10), entry('a', 'c', 50, { rxBytes: 5 }), entry('c', 'a', 5, { mirror: true })], {
			subnetTraffic: [entry('a', '10.0.0.1', 20, { proto: 17 })]
		}),
		log('b', [entry('b', 'c', 30)])
	];

	it('flattens groups into one row per pair, busiest first, without mirrors', () => {
		const rows = flattenLogs(logs);
		expect(rows.map((r) => `${r.src}>${r.dst}`)).toEqual(['a>c', 'b>c', 'a>10.0.0.1', 'a>b']);
		expect(rows[2]).toMatchObject({ trafficType: 'subnet', protocol: 'udp' });
	});

	it('keeps only the rows that touch a matched node', () => {
		const rows = filterRows(flattenLogs(logs), {
			trafficTypes: ['virtual', 'subnet'],
			touching: nodeKeys([{ id: 'b', ips: [] }])
		});
		expect(rows.map((r) => `${r.src}>${r.dst}`)).toEqual(['b>c', 'a>b']);
	});

	it('matches either direction of a pair and honors traffic types', () => {
		const rows = flattenLogs(logs);
		const between = { source: new Set(['c']), target: new Set(['a']) };
		expect(filterRows(rows, { trafficTypes: ['virtual'], between })).toHaveLength(1);
		expect(filterRows(rows, { trafficTypes: ['subnet'] })).toHaveLength(1);
		expect(filterRows(rows, { trafficTypes: [] })).toHaveLength(0);
	});

	it('sorts without changing the input and totals every row', () => {
		const rows = flattenLogs(logs);
		expect(sortRows(rows, 'txBytes', 'asc')[0].txBytes).toBe(10);
		expect(rows[0].txBytes).toBe(50);
		expect(sortRows(rows, 'protocol', 'desc')[0].protocol).toBe('udp');
		expect(summarizeRows(rows)).toEqual({ count: 4, totalTx: 110, totalRx: 5 });
	});

	it('labels the count as shown of total', () => {
		expect(rowCountLabel(3, 3)).toBe('3 of 3 entries');
		expect(rowCountLabel(1, 1)).toBe('1 of 1 entry');
	});
});

describe('portSummary', () => {
	it('shortens the port list for the table', () => {
		const ports = [1, 2, 3, 4, 5].map((port) => ({ port, proto: 6, bytes: 10 - port }));
		expect(portSummary(ports).short).toBe('1, 2, 3 +2');
		expect(portSummary([]).short).toBe('');
	});

	it('keeps the protocol number of uncommon protocols', () => {
		expect(portSummary([{ port: 9, proto: 132, bytes: 1 }]).full).toBe('132/9');
	});
});
