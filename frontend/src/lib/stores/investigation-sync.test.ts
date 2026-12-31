import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';

function setLocation(href: string) {
	const url = new URL(href);
	(globalThis as unknown as { window: { location: unknown } }).window.location = {
		href: url.href,
		search: url.search,
		pathname: url.pathname
	};
}

vi.mock('$app/navigation', () => ({
	pushState: (url: URL) => setLocation(url.href),
	replaceState: (url: URL) => setLocation(url.href)
}));
vi.mock('$app/state', () => ({ page: { url: new URL('http://tsflow.test/'), state: {} } }));
vi.mock('./live-mode', () => ({ refreshVisibleData: vi.fn(async () => {}) }));

import { uiStore } from './ui-store';
import { debouncedFilterStore, filterStore } from './filter-store';
import { devices, filteredEdges, filteredNodes, networkLogs } from './network-store';
import { tailnets } from './tailnet-store';
import type { Device } from '#lib/types';
import { selectionOnGraph } from './selection-highlight';
import { copyRangeLink } from './time-range-history';
import { followNavigation, resetInvestigationSyncForTests, restoreInvestigation, startInvestigationSync } from './investigation-sync';
import { convertAggregatedFlowsToNetworkLogs } from '#lib/utils/aggregate-logs';
import { filterRows, flattenLogs } from '#lib/components/logs/log-rows';
import { parsePortQuery } from '#lib/utils/search-query';

const port = (p: number) => [{ port: p, proto: 6, bytes: 10 }];
const flow = (src: string, dst: string, tx: number, rx: number) => ({
	srcNodeId: src,
	dstNodeId: dst,
	trafficType: 'virtual',
	totalTxBytes: 10,
	totalRxBytes: 10,
	totalTxPkts: 1,
	totalRxPkts: 1,
	flowCount: 1,
	directional: true,
	protocol: 6,
	txPorts: port(tx),
	rxPorts: port(rx)
});
const logs = convertAggregatedFlowsToNetworkLogs(
	[flow('10.0.0.1', '10.0.0.2', 443, 5432), flow('10.0.0.1', '10.0.1.3', 22, 22)],
	new Date('2026-03-01T12:00:00Z'),
	new Date('2026-03-01T13:00:00Z')
);

const params = () => new URLSearchParams(window.location.search);
const settle = () => vi.runAllTimersAsync();
let stop: (() => void) | null = null;
let listeners: Record<string, () => void> = {};
let copied = '';

beforeEach(() => {
	vi.useFakeTimers();
	listeners = {};
	vi.stubGlobal('window', {
		location: {},
		addEventListener: (name: string, fn: () => void) => (listeners[name] = fn),
		removeEventListener: (name: string) => delete listeners[name]
	});
	vi.stubGlobal('navigator', { clipboard: { writeText: async (text: string) => void (copied = text) } });
	setLocation('http://tsflow.test/?tailnet=lab');
	filterStore.reset();
	uiStore.reset();
	resetInvestigationSyncForTests();
	networkLogs.set(logs);
});

afterEach(() => {
	stop?.();
	stop = null;
	networkLogs.set([]);
	devices.set([]);
	tailnets.set([]);
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe('investigation sync', () => {
	it('restores a link and writes changes back', async () => {
		setLocation('http://tsflow.test/?tailnet=lab&q=10.0.0.0%2F24&device=10.0.0.2&types=virtual');
		restoreInvestigation(window.location.search);
		expect(get(debouncedFilterStore).search).toBe('10.0.0.0/24');
		expect(get(filterStore).trafficTypes).toEqual(['virtual']);
		expect(get(uiStore).selectedNodeId).toBe('10.0.0.2');

		stop = startInvestigationSync();
		uiStore.clearSelection();
		filterStore.setSearch('');
		await settle();
		expect(params().has('q')).toBe(false);
		expect(params().has('device')).toBe(false);
		expect(params().get('types')).toBe('virtual');
		expect(params().get('tailnet')).toBe('lab');
	});

	it('leaves a plain visit alone until something changes', async () => {
		stop = startInvestigationSync();
		await settle();
		expect(window.location.search).toBe('?tailnet=lab');
		uiStore.selectEdge('10.0.0.1<->10.0.0.2|virtual');
		await settle();
		expect(params().get('edge')).toBe('10.0.0.1<->10.0.0.2|virtual');
		expect(params().get('types')).toBe('virtual,subnet');
	});

	it('keeps in-app state when the address has none, and across Back', async () => {
		filterStore.setSearch('web');
		uiStore.selectNode('10.0.0.1');
		restoreInvestigation(window.location.search);
		stop = startInvestigationSync();
		await settle();
		expect(params().get('q')).toBe('web');
		setLocation('http://tsflow.test/?tailnet=lab&from=now-1h&to=now');
		listeners.popstate();
		await settle();
		expect(params().get('device')).toBe('10.0.0.1');
		expect(params().get('from')).toBe('now-1h');
	});

	it('puts the latest search in a copied link', async () => {
		stop = startInvestigationSync();
		filterStore.setSearch('port:443');
		expect(await copyRangeLink()).toBe(true);
		const link = new URL(copied).searchParams;
		expect(link.get('q')).toBe('port:443');
		expect(link.get('types')).toBe('virtual,subnet');
		expect(link.get('to')).toBe('now');
	});

	it('dims the graph only for a selection that is on it', () => {
		uiStore.selectNode('missing');
		expect(get(selectionOnGraph)).toBe(false);
		uiStore.selectNode('10.0.0.1');
		expect(get(selectionOnGraph)).toBe(true);
	});

	it('follows a navigation that keeps the page mounted', async () => {
		uiStore.selectNode('10.0.0.1');
		stop = startInvestigationSync();
		await settle();
		setLocation('http://tsflow.test/?tailnet=lab');
		followNavigation(window.location.search);
		await settle();
		expect(params().get('device')).toBe('10.0.0.1');
		setLocation('http://tsflow.test/?tailnet=lab&device=10.0.0.2');
		followNavigation(window.location.search);
		await settle();
		expect(get(uiStore).selectedNodeId).toBe('10.0.0.2');
	});

	it('ignores a linked connection that is not on the graph', () => {
		uiStore.selectEdge('10.0.0.1<->10.9.9.9|virtual');
		expect(get(selectionOnGraph)).toBe(false);
		uiStore.selectEdge('10.0.0.1<->10.0.0.2|virtual');
		expect(get(selectionOnGraph)).toBe(true);
	});

	it('names the only visible tailnet in shared links', async () => {
		setLocation('http://tsflow.test/');
		tailnets.set([{ id: 'default', displayName: '-', poller: { running: true } }]);
		stop = startInvestigationSync();
		await copyRangeLink();
		expect(new URL(copied).searchParams.has('tailnet')).toBe(false);
		tailnets.set([{ id: 'lab', displayName: 'Lab', poller: { running: true } }]);
		uiStore.selectNode('10.0.0.1');
		await settle();
		expect(params().get('tailnet')).toBe('lab');
		setLocation('http://tsflow.test/');
		await copyRangeLink();
		expect(new URL(copied).searchParams.get('tailnet')).toBe('lab');
	});

	it('resolves the hostname of a device without traffic', () => {
		networkLogs.set([]);
		devices.set([{ id: 'nIdle', name: 'idle.example.ts.net', hostname: 'idle', addresses: ['100.64.0.7'] } as Device]);
		uiStore.selectNode('idle');
		stop = startInvestigationSync();
		expect(get(uiStore).selectedNodeId).toBe('nIdle');
	});

	it('stops writing once the page is left', async () => {
		stop = startInvestigationSync();
		stop();
		stop = null;
		uiStore.selectNode('10.0.0.1');
		await settle();
		expect(params().has('device')).toBe(false);
	});
});

describe('port and CIDR search on the graph', () => {
	it('keeps only connections on the port, in either direction', () => {
		filterStore.restoreSearch('port:5432');
		expect(get(filteredEdges).map((e) => e.id)).toEqual(['10.0.0.1<->10.0.0.2|virtual']);
		expect(get(filteredNodes).map((n) => n.id).sort()).toEqual(['10.0.0.1', '10.0.0.2']);
		const rows = filterRows(flattenLogs(logs), { trafficTypes: ['virtual'], ports: parsePortQuery('port:5432') });
		expect(rows.map((r) => r.dst)).toEqual(['10.0.0.2']);
	});

	it('narrows to a subnet', () => {
		filterStore.restoreSearch('10.0.1.0/24');
		expect(get(filteredEdges).map((e) => e.id)).toEqual(['10.0.0.1<->10.0.1.3|virtual']);
	});
});
