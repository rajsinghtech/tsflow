import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { tailscaleService, type AggregatedFlow, type AggregatedFlowsResponse } from '#lib/services/tailscale-service';
import type { NetworkLog } from '#lib/types';
import './ui-store';
import { clearNetworkData, filteredEdges, loadNetworkData, networkLogs, networkStats, rawLogs, startAutoRefresh, stopAutoRefresh } from './network-store';
import { filterStore } from './filter-store';
import { dataSourceStore } from './data-source-store';
import { scopeCovers, trafficTypeScope } from './traffic-type-scope';
import { findHiddenTraffic, hiddenTraffic } from './hidden-traffic';

function flow(src: string, dst: string, trafficType: string, bytes: number): AggregatedFlow {
	return { srcNodeId: src, dstNodeId: dst, trafficType, totalTxBytes: bytes, totalRxBytes: 0, totalTxPkts: 1, totalRxPkts: 0, flowCount: 1, protocol: 6 };
}

let stored: AggregatedFlow[] = [];
let requested: (string[] | undefined)[] = [];

function respond(types?: string[]): AggregatedFlowsResponse {
	const flows = types ? stored.filter((f) => types.includes(f.trafficType)) : stored;
	return { flows, metadata: { count: flows.length, start: '', end: '', source: 'database' } };
}

function typesIn(logs: NetworkLog[]): string[] {
	const seen = new Set<string>();
	for (const log of logs) {
		if (log.virtualTraffic.length) seen.add('virtual');
		if (log.subnetTraffic.length) seen.add('subnet');
		if (log.exitTraffic?.length) seen.add('exit');
		if (log.physicalTraffic.length) seen.add('physical');
	}
	return [...seen].sort();
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('traffic type scope', () => {
	it('orders the active types and treats none as all', () => {
		expect(trafficTypeScope(['subnet', 'virtual'])).toEqual(['virtual', 'subnet']);
		expect(trafficTypeScope([])).toBeNull();
	});

	it('covers subsets only', () => {
		expect(scopeCovers(null, ['exit'])).toBe(true);
		expect(scopeCovers(['virtual', 'subnet'], ['subnet'])).toBe(true);
		expect(scopeCovers(['virtual'], ['virtual', 'exit'])).toBe(false);
		expect(scopeCovers(['virtual'], null)).toBe(false);
		expect(scopeCovers(['virtual', 'subnet', 'exit', 'physical'], null)).toBe(true);
	});
});

describe('loading the active traffic types', () => {
	beforeEach(() => {
		clearNetworkData();
		filterStore.setTrafficTypes(['virtual', 'subnet']);
		dataSourceStore.setSelectedRange(new Date('2026-03-01T12:00:00Z'), new Date('2026-03-01T13:00:00Z'));
		stored = [
			flow('a', 'b', 'virtual', 100),
			flow('a', '10.0.0.1', 'subnet', 50),
			flow('a', 'internet', 'exit', 30),
			flow('a', '127.3.3.40', 'physical', 200)
		];
		requested = [];
		vi.spyOn(tailscaleService, 'getDevices').mockResolvedValue([]);
		vi.spyOn(tailscaleService, 'getServicesRecords').mockResolvedValue({ services: {}, records: {} });
		vi.spyOn(tailscaleService, 'getAggregatedFlows').mockImplementation(async (_s, _e, types) => {
			requested.push(types);
			return respond(types);
		});
		startAutoRefresh();
	});

	afterEach(() => {
		stopAutoRefresh();
		clearNetworkData();
		vi.restoreAllMocks();
	});

	it('requests only the active types', async () => {
		await loadNetworkData();
		expect(requested).toEqual([['virtual', 'subnet']]);
		expect(typesIn(get(rawLogs))).toEqual(['subnet', 'virtual']);
		expect(get(networkStats).totalBytes).toBe(150);
	});

	it('reloads when a type that is not loaded is turned on', async () => {
		await loadNetworkData();
		filterStore.toggleTrafficType('exit');
		await settle();
		expect(requested).toEqual([['virtual', 'subnet'], ['virtual', 'subnet', 'exit']]);
		expect(typesIn(get(rawLogs))).toEqual(['exit', 'subnet', 'virtual']);
		expect(get(networkStats).totalBytes).toBe(180);
	});

	it('drops a type turned off without another request', async () => {
		await loadNetworkData();
		filterStore.toggleTrafficType('subnet');
		await settle();
		expect(typesIn(get(rawLogs))).toEqual(['virtual']);
		expect(typesIn(get(networkLogs))).toEqual(['virtual']);
		filterStore.toggleTrafficType('subnet');
		await settle();
		expect(requested).toHaveLength(1);
		expect(typesIn(get(rawLogs))).toEqual(['subnet', 'virtual']);
	});

	it('sends one request when the caller reloads in the same tick', async () => {
		await loadNetworkData();
		filterStore.setTrafficTypes(['physical']);
		await loadNetworkData();
		await settle();
		expect(requested).toEqual([['virtual', 'subnet'], ['physical']]);
	});

	it('loads every type when none is active, so the empty graph can offer them', async () => {
		await loadNetworkData();
		filterStore.setTrafficTypes([]);
		await settle();
		expect(requested[1]).toBeUndefined();
		expect(typesIn(get(rawLogs))).toHaveLength(4);
		expect(get(filteredEdges)).toHaveLength(0);
	});

	it('keeps hidden traffic when the active types have none, so the window is not empty', async () => {
		stored = [flow('a', '127.3.3.40', 'physical', 200)];
		await loadNetworkData();
		expect(requested).toEqual([['virtual', 'subnet'], undefined]);
		expect(typesIn(get(networkLogs))).toEqual(['physical']);
		expect(get(filteredEdges)).toHaveLength(0);
		filterStore.setTrafficTypes(['physical']);
		await settle();
		expect(requested).toHaveLength(2);
		expect(get(networkStats).totalBytes).toBe(200);
	});

	it('finds matches in switched-off types that were not loaded', async () => {
		await loadNetworkData();
		const filters = { search: 'internet', trafficTypes: get(filterStore).trafficTypes, deviceScope: null };
		findHiddenTraffic(filters);
		expect(get(hiddenTraffic).state).toBe('loading');
		await settle();
		expect(requested[1]).toEqual(['exit', 'physical']);
		expect(get(hiddenTraffic)).toEqual({ state: 'found', types: ['exit'] });
		expect(typesIn(get(rawLogs))).toEqual(['subnet', 'virtual']);

		findHiddenTraffic({ ...filters, search: '127.3.3.40' });
		await settle();
		expect(get(hiddenTraffic)).toEqual({ state: 'found', types: ['physical'] });

		filterStore.setTrafficTypes(['virtual', 'subnet', 'exit']);
		await settle();
		expect(requested).toHaveLength(2);
		expect(typesIn(get(rawLogs))).toEqual(['exit', 'subnet', 'virtual']);
	});

	it('reports a failed lookup of switched-off types and tries again later', async () => {
		await loadNetworkData();
		vi.spyOn(console, 'error').mockImplementation(() => {});
		vi.mocked(tailscaleService.getAggregatedFlows).mockRejectedValueOnce(new Error('down'));
		const filters = { search: 'internet', trafficTypes: get(filterStore).trafficTypes, deviceScope: null };
		findHiddenTraffic(filters);
		await settle();
		expect(get(hiddenTraffic).state).toBe('error');
		findHiddenTraffic(filters);
		await settle();
		expect(get(hiddenTraffic)).toEqual({ state: 'found', types: ['exit'] });
	});

	it('does not reload while the Traffic page is closed', async () => {
		await loadNetworkData();
		stopAutoRefresh();
		filterStore.toggleTrafficType('exit');
		await settle();
		expect(requested).toHaveLength(1);
	});
});
