import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { APIError } from '#lib/services/api-service';
import {
	tailscaleService,
	type AggregatedFlow,
	type AggregatedFlowsResponse,
	type GraphQuery,
	type ServerGraphDevice
} from '#lib/services/tailscale-service';
import type { Device } from '#lib/types';
import { uiStore } from './ui-store';
import { clearNetworkData, filteredEdges, filteredNodes, loadNetworkData, networkLogs, networkStats, processedNetwork, rawLogs, searchMatchedNodeIds, startAutoRefresh, stopAutoRefresh } from './network-store';
import { filterStore } from './filter-store';
import { dataSourceStore } from './data-source-store';
import { partialFlows as flowCoverage } from './partial-flows';
import { findHiddenTraffic, hiddenTraffic } from './hidden-traffic';
import { detailState, expandServerGroups, groupedView, loadFullGraph, narrowState } from './server-graph-store';

const device = (id: string, user = ''): Device => ({
	id, name: `${id}.example.ts.net`, hostname: id, addresses: [], os: '', clientVersion: '', lastSeen: '', online: true, user, authorized: true, isExternal: false
});
const flow = (src: string, dst: string, bytes: number): AggregatedFlow => ({
	srcNodeId: src, dstNodeId: dst, trafficType: 'virtual', totalTxBytes: bytes, totalRxBytes: 0, totalTxPkts: 1, totalRxPkts: 0, flowCount: 1, protocol: 6
});
const node = (id: string, tx: number, rx: number, connections: number, group?: string): ServerGraphDevice => ({ id, txBytes: tx, rxBytes: rx, connections, group });

const all = [flow('hub', 'alpha', 100), flow('hub', 'beta', 50), flow('alpha', 'beta', 10)];
const nodes = [node('alpha', 10, 100, 2), node('beta', 0, 60, 2), node('hub', 150, 0, 2)];
const stats = { totalNodes: 3, totalConnections: 3, totalBytes: 160, tailscaleNodes: 3, externalNodes: 0 };
const pick = (...ids: string[]) => nodes.filter((n) => ids.includes(n.id));
const meta = (count: number, totalCount = count) => ({ count, totalCount, truncated: count < totalCount, start: '', end: '', source: 'database' });

function serve(q?: GraphQuery): AggregatedFlowsResponse {
	if (!q) return { flows: all, metadata: meta(3) };
	if (q.mode === 'types') return { flows: [], graph: { mode: 'types', snapshot: 's2', devices: [{ ...node('internet', 0, 5, 1), types: ['exit', 'physical'] }] }, metadata: meta(0) };
	if (q.ports === '22') return { flows: [], graph: { mode: 'full', snapshot: 's1', devices: [] }, metadata: meta(0) };
	if (q.ports) return { flows: [all[0]], graph: { mode: 'full', snapshot: 's1', devices: pick('alpha', 'hub') }, metadata: meta(1) };
	if (q.mode === 'nodes') return { flows: [], graph: { mode: 'nodes', snapshot: 's1', digest: 'd1', devices: nodes }, metadata: meta(0) };
	if (q.mode === 'detail') {
		const flows = all.filter((f) => {
			const ends = [f.srcNodeId, f.dstNodeId];
			return ends.includes(q.node!) && (!q.peer || ends.includes(q.peer));
		});
		return { flows, graph: { mode: 'detail', snapshot: 's1', devices: pick(...flows.flatMap((f) => [f.srcNodeId, f.dstNodeId])) }, metadata: meta(flows.length) };
	}
	if (q.expand) {
		return { flows: [], graph: { mode: 'grouped', snapshot: 's1', groups: [{ id: 'group:tag:x', kind: 'tag', label: 'tag:x', memberCount: 2, totalBytes: 170, connections: 4, expanded: true }], devices: [node('alpha', 10, 100, 2, 'group:tag:x'), node('beta', 0, 60, 2, 'group:tag:x'), nodes[2]], stats }, metadata: meta(0) };
	}
	if (q.match?.bits === 'Ag') {
		return { flows: all.slice(1), graph: { mode: 'full', snapshot: 's1', devices: nodes }, metadata: meta(2) };
	}
	if (q.match) {
		// Pretend a search for alpha is too broad to send whole.
		return { flows: [all[0]], graph: { mode: 'grouped', snapshot: 's1', groups: [], devices: pick('hub'), flowDevices: pick('alpha'), stats }, metadata: meta(1, 2) };
	}
	return {
		flows: [all[0]],
		graph: { mode: 'grouped', snapshot: 's1', groups: [{ id: 'group:tag:x', kind: 'tag', label: 'tag:x', memberCount: 2, totalBytes: 170, connections: 4 }], devices: pick('hub'), flowDevices: pick('alpha'), edges: [{ source: 'group:tag:x', target: 'hub', trafficType: 'virtual', txBytes: 0, rxBytes: 150 }], stats, peak: nodes[2] },
		metadata: meta(1, 3)
	};
}

let calls: (GraphQuery | undefined)[] = [];
let handler: (q?: GraphQuery) => AggregatedFlowsResponse = serve;
const settle = () => vi.advanceTimersByTimeAsync(10);
const logCount = () => get(rawLogs).reduce((n, log) => n + log.virtualTraffic.length, 0);

async function search(text: string) {
	filterStore.setSearch(text);
	await vi.advanceTimersByTimeAsync(350);
	await vi.advanceTimersByTimeAsync(10);
}

describe('server-grouped graph', () => {
	beforeEach(async () => {
		vi.useFakeTimers();
		uiStore.clearSelection();
		filterStore.reset();
		clearNetworkData();
		dataSourceStore.setSelectedRange(new Date('2026-03-01T12:00:00Z'), new Date('2026-03-01T13:00:00Z'));
		calls = [];
		handler = serve;
		vi.spyOn(tailscaleService, 'getDevices').mockResolvedValue([device('alpha'), device('beta', 'bob@example.com'), device('hub')]);
		vi.spyOn(tailscaleService, 'getServicesRecords').mockResolvedValue({ services: {}, records: {} });
		vi.spyOn(tailscaleService, 'getAggregatedFlows').mockImplementation(async (_s, _e, _t, _sig, q) => {
			calls.push(q);
			return handler(q);
		});
		startAutoRefresh();
		await loadNetworkData();
	});
	afterEach(() => {
		stopAutoRefresh();
		clearNetworkData();
		filterStore.reset();
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it('serves whole-graph totals and the largest flows', () => {
		expect(calls).toEqual([{ mode: 'auto' }]);
		expect(get(networkStats)).toEqual(stats);
		expect(get(groupedView)!.model.groupCount).toBe(1);
		expect(get(flowCoverage)).toMatchObject({ shown: 1, total: 3 });
		expect(get(filteredEdges).map((e) => e.id)).toEqual(['alpha<->hub|virtual']);
		expect(get(filteredNodes).find((n) => n.id === 'alpha')!.totalBytes).toBe(110);
	});

	it('loads every flow of a selected device and restores the overview after', async () => {
		uiStore.selectNode('hub');
		expect(get(detailState).state).toBe('loading');
		await settle();
		expect(calls[1]).toMatchObject({ mode: 'detail', node: 'hub', snapshot: 's1' });
		expect(get(detailState).state).toBe('idle');
		expect(logCount()).toBe(2);
		expect(get(flowCoverage)).toBeNull();
		expect(get(filteredNodes).some((n) => n.id === 'beta')).toBe(true);
		uiStore.clearSelection();
		expect(logCount()).toBe(1);
		expect(get(flowCoverage)).toMatchObject({ shown: 1, total: 3 });
	});

	it('resolves a linked device named by hostname', async () => {
		uiStore.selectNode('HUB');
		await settle();
		expect(get(uiStore).selectedNodeId).toBe('hub');
		expect(logCount()).toBe(2);
		expect(calls.filter((c) => c?.mode === 'detail')).toHaveLength(2);
	});

	it('filters port searches on the server', async () => {
		await search('port:');
		expect(calls).toHaveLength(1);
		expect(get(filteredNodes)).toHaveLength(0);
		await search('port:22');
		expect(get(networkLogs).length).toBeGreaterThan(0);
		expect(get(filteredNodes)).toHaveLength(0);
		await search('port:443,8000-8100');
		expect(calls[2]).toMatchObject({ mode: 'auto', ports: '443,8000-8100' });
		expect(calls[2]!.match).toBeUndefined();
		await search('');
		expect(get(groupedView)).not.toBeNull();
	});

	it('redraws after a refresh with the same groups', async () => {
		const before = get(groupedView)!.key;
		uiStore.selectNode('hub');
		await settle();
		expect(get(groupedView)!.key).toBe(before);
		await loadNetworkData();
		expect(get(groupedView)!.key).not.toBe(before);
	});

	it('keeps the graph when a broad search excludes the selection', async () => {
		handler = (q) => (q?.mode === 'detail' ? { ...serve(q), flows: [all[1]] } : serve(q));
		uiStore.selectNode('hub');
		await settle();
		await search('alpha');
		expect(get(groupedView)).not.toBeNull();
		expect(get(filteredEdges)).toHaveLength(0);
		expect(get(networkLogs).length).toBeGreaterThan(0);
		// The table still finds the hidden selection.
		expect(get(processedNetwork).links.map((l) => l.id)).toContain('beta<->hub|virtual');
		uiStore.clearSelection();
		expect(get(processedNetwork).links.map((l) => l.id)).not.toContain('beta<->hub|virtual');
	});

	it('loads a selection that an empty search hides', async () => {
		await search('nothing-here');
		uiStore.selectNode('beta');
		await settle();
		expect(get(filteredNodes)).toHaveLength(0);
		expect(get(processedNetwork).nodes.some((n) => n.id === 'beta')).toBe(true);
		expect(logCount()).toBe(2);
	});

	it('keeps the previous result while the next search loads or fails', async () => {
		await search('beta');
		handler = () => {
			throw new Error('boom');
		};
		await search('hub');
		expect(get(narrowState).state).toBe('error');
		expect(get(filteredNodes)).toHaveLength(3);
		await search('beta');
		expect(get(narrowState).state).toBe('idle');
	});

	it('asks the server which switched-off types match', async () => {
		await search('internet');
		findHiddenTraffic(get(filterStore));
		await settle();
		expect(vi.mocked(tailscaleService.getAggregatedFlows).mock.calls.at(-1)![2]).toEqual(['exit', 'physical']);
		expect(get(hiddenTraffic)).toEqual({ state: 'found', types: ['exit'] });
	});

	it('uses the service names the server grouped with', async () => {
		handler = (q) => {
			const r = serve(q);
			const names = { services: { 'svc:api': { name: 'svc:api', addrs: ['100.100.0.9'] } }, records: {} };
			return { ...r, graph: { ...r.graph!, names, devices: [{ ...node('svc:api', 1, 0, 1), endpoints: ['100.100.0.9'] }] } };
		};
		await loadNetworkData();
		expect(get(filteredNodes).find((n) => n.id === 'svc:api')).toMatchObject({ displayName: 'api', isVIPService: true });
	});

	it('loads both directions of a selected connection', async () => {
		uiStore.selectEdge('alpha<->hub|virtual');
		await settle();
		expect(calls[1]).toMatchObject({ mode: 'detail', node: 'alpha', peer: 'hub' });
		expect(get(filteredEdges)).toHaveLength(1);
	});

	it('reports a failed detail load', async () => {
		handler = () => {
			throw new Error('boom');
		};
		uiStore.selectNode('hub');
		await settle();
		expect(get(detailState)).toEqual({ state: 'error', message: 'boom' });
	});

	it('expands a group on demand', async () => {
		const opened = await expandServerGroups(['group:tag:x'], 'group:tag:x');
		expect(calls[1]).toMatchObject({ expand: ['group:tag:x'], boundary: 'group:tag:x' });
		expect(opened!.model.nodes.map((n) => n.id)).toEqual(['alpha', 'beta', 'hub']);
		expect(get(filteredNodes).some((n) => n.id === 'beta')).toBe(true);
	});

	it('runs search on the client and keeps neighbor totals', async () => {
		await search('beta');
		expect(calls.slice(1).map((c) => c!.mode)).toEqual(['nodes', 'auto']);
		expect(calls[2]!.match).toEqual({ digest: 'd1', bits: 'Ag' });
		expect(get(groupedView)).toBeNull();
		expect([...get(searchMatchedNodeIds)]).toEqual(['beta']);
		expect(get(networkStats).totalBytes).toBe(60);
		expect(get(filteredNodes).find((n) => n.id === 'hub')!.totalBytes).toBe(150);
		await search('');
		expect(get(groupedView)).not.toBeNull();
		expect(calls).toHaveLength(3);
	});

	it('limits a selection inside a broad search to matching flows', async () => {
		await search('alpha');
		uiStore.selectNode('hub');
		await settle();
		expect(get(filteredEdges).map((e) => e.id)).toEqual(['alpha<->hub|virtual']);
		expect([...get(searchMatchedNodeIds)]).toEqual(['alpha']);
		// Detail panels describe the whole device, as on a full graph.
		expect(logCount()).toBe(2);
	});

	it('loads the other flows of a neighbor selected inside a search', async () => {
		await search('beta');
		uiStore.selectNode('beta');
		await settle();
		expect(calls).toHaveLength(3);
		uiStore.selectNode('hub');
		await settle();
		expect(calls[3]).toMatchObject({ mode: 'detail', node: 'hub' });
		expect(get(rawLogs).flatMap((l) => l.virtualTraffic).map((t) => t.dst).sort()).toEqual(['alpha', 'beta']);
		expect(get(networkStats).totalBytes).toBe(60);
		uiStore.clearSelection();
		expect(get(rawLogs).flatMap((l) => l.virtualTraffic).map((t) => t.dst)).toEqual(['beta', 'beta']);
	});

	it('shows an empty result without a request when nothing matches', async () => {
		await search('nothing-here');
		expect(calls).toHaveLength(2);
		expect(get(filteredNodes)).toHaveLength(0);
		expect(logCount()).toBe(1);
		expect(get(flowCoverage)).toBeNull();
	});

	it('applies the device scope', async () => {
		filterStore.setDeviceScope({ owners: ['bob@example.com'], tags: [] });
		await settle();
		expect(calls[2]).toMatchObject({ match: { bits: 'Ag' }, openMatched: false });
	});

	it('refetches the node list once when it went stale', async () => {
		let stale = true;
		handler = (q) => {
			if (q?.match && stale) {
				stale = false;
				throw new APIError(409, 'stale');
			}
			return serve(q);
		};
		await search('beta');
		expect(calls.slice(1).map((c) => c!.mode)).toEqual(['nodes', 'auto', 'nodes', 'auto']);
		expect(get(narrowState).state).toBe('idle');
	});

	it('reloads when any traffic type changes', async () => {
		filterStore.toggleTrafficType('subnet');
		await settle();
		expect(calls).toHaveLength(2);
	});

	it('reloads after every type was turned off and one back on', async () => {
		filterStore.setTrafficTypes([]);
		await settle();
		expect(get(groupedView)).toBeNull();
		expect(get(flowCoverage)).toBeNull();
		filterStore.setTrafficTypes(['virtual']);
		await settle();
		expect(calls).toHaveLength(3);
		expect(get(groupedView)).not.toBeNull();
	});

	it('keeps the selection across a refresh', async () => {
		uiStore.selectNode('hub');
		await settle();
		await loadNetworkData();
		expect(logCount()).toBe(2);
	});

	it('loads every flow on request', async () => {
		loadFullGraph();
		await settle();
		expect(calls[1]).toBeUndefined();
		expect(get(groupedView)).toBeNull();
		expect(logCount()).toBe(3);
	});

	it('clears grouped state with the rest of the data', () => {
		clearNetworkData();
		expect(get(groupedView)).toBeNull();
		expect(get(networkStats).totalNodes).toBe(0);
	});
});
