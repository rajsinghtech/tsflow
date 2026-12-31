import { describe, expect, it } from 'vitest';
import fixture from '../../../../backend/internal/handlers/testdata/graph-parity.json';
import type { AggregatedFlow, ServerGraph, ServerGraphDevice } from '#lib/services/tailscale-service';
import type { Device } from '#lib/types';
import { convertAggregatedFlowsToNetworkLogs } from '#lib/utils/aggregate-logs';
import { processNetworkLogs } from '#lib/utils/network-processor';
import { buildRenderModel } from './aggregate';
import { collapsedServerGraph, linkEndpoints, matchBitmap, serverNodes, serverRenderModel } from './server-graph';

const flows = fixture.flows as AggregatedFlow[];

// The device list the store builds: listed devices plus one per unknown endpoint.
function allDevices(): Device[] {
	const byId = new Map<string, Device>((fixture.devices as unknown as Device[]).map((d) => [d.id, d]));
	const add = (id: string, name?: string) => {
		if (!byId.has(id)) byId.set(id, { id, name: name || id, hostname: id, user: '', addresses: [], tags: [] } as unknown as Device);
	};
	for (const f of flows) {
		add(f.srcNodeId, f.srcDisplayName);
		add(f.dstNodeId, f.dstDisplayName);
	}
	return [...byId.values()];
}

const byId = <T extends { id: string }>(list: T[]) => [...list].sort((a, b) => (a.id < b.id ? -1 : 1));

describe('parity with the server graph', () => {
	// backend/internal/handlers/graph_handlers_test.go checks the same file.
	const logs = convertAggregatedFlowsToNetworkLogs(flows, new Date(0), new Date(60000));
	const { nodes, links } = processNetworkLogs(logs, allDevices(), fixture.services, fixture.records);
	const model = buildRenderModel(nodes, links, new Set());

	it('builds the same nodes, groups and edges', () => {
		const actual = {
			nodes: byId(nodes).map((n) => ({ id: n.id, txBytes: n.txBytes, rxBytes: n.rxBytes, connections: n.connections, ports: [...n.incomingPorts].sort((a, b) => a - b) })),
			groups: byId(model.nodes.filter((n) => n.kind === 'group')).map((n) => ({ id: n.id, label: n.label, memberCount: n.memberCount, totalBytes: n.totalBytes, connections: n.connections })),
			edges: byId(model.edges).map((e) => ({ id: e.id, totalBytes: e.totalBytes })),
			tailscaleNodes: nodes.filter((n) => n.isTailscale).length
		};
		expect(actual).toEqual(fixture.expected);
	});

	it('rebuilds the same nodes from server descriptions', () => {
		const described: ServerGraphDevice[] = fixture.expected.nodes.map((n) => ({
			...n,
			endpoints: (fixture.endpoints as Record<string, string[]>)[n.id]
		}));
		const rebuilt = serverNodes(described, allDevices(), fixture.services, fixture.records);
		expect(rebuilt.size).toBe(nodes.length);
		for (const n of nodes) {
			const r = rebuilt.get(n.id)!;
			expect([r.displayName, r.user, r.isTailscale, r.totalBytes, r.connections, r.isVIPService]).toEqual([
				n.displayName, n.user, n.isTailscale, n.totalBytes, n.connections, n.isVIPService
			]);
			expect([...r.tags].sort()).toEqual([...n.tags].sort());
			expect([...r.ips].sort()).toEqual([...n.ips].sort());
		}
	});
});

describe('server graph model', () => {
	const graph: ServerGraph = {
		mode: 'grouped',
		snapshot: 's',
		groups: [
			{ id: 'group:tag:a', kind: 'tag', label: 'tag:a', memberCount: 2, totalBytes: 30, connections: 2, expanded: true },
			{ id: 'group:tag:b', kind: 'tag', label: 'tag:b', memberCount: 3, totalBytes: 30, connections: 3 }
		],
		devices: [
			{ id: 'a1', txBytes: 10, rxBytes: 0, connections: 1, group: 'group:tag:a' },
			{ id: 'a2', txBytes: 20, rxBytes: 0, connections: 1, group: 'group:tag:a' }
		],
		edges: [{ source: 'a1', target: 'group:tag:b', trafficType: 'virtual', txBytes: 10, rxBytes: 0 }],
		collapsedEdges: [{ source: 'group:tag:a', target: 'group:tag:b', trafficType: 'virtual', txBytes: 25, rxBytes: 5 }],
		stats: { totalNodes: 5, totalConnections: 3, totalBytes: 30, tailscaleNodes: 5, externalNodes: 0 }
	};
	const nodes = serverNodes(graph.devices, [], {}, {});

	it('replaces open groups with their members', () => {
		const model = serverRenderModel(graph, nodes);
		expect(model.nodes.map((n) => n.id)).toEqual(['group:tag:b', 'a1', 'a2']);
		expect(model.groupCount).toBe(1);
		expect(model.deviceCount).toBe(5);
	});

	it('closes every group', () => {
		const model = serverRenderModel(collapsedServerGraph(graph), nodes);
		expect(model.nodes.map((n) => n.id)).toEqual(['group:tag:a', 'group:tag:b']);
		expect(model.edges[0]).toMatchObject({ id: 'group:tag:a<->group:tag:b|virtual', totalBytes: 30 });
	});

	it('keeps a device the browser resolves differently', () => {
		const kept = serverNodes([{ id: 'svc:api', endpoints: ['100.100.0.9'], txBytes: 5, rxBytes: 0, connections: 1 }], [], {}, {});
		expect(kept.get('svc:api')).toMatchObject({ id: 'svc:api', ip: '100.100.0.9', totalBytes: 5 });
	});

	it('encodes matches as a bitmap', () => {
		const ids = Array.from({ length: 10 }, (_, i) => `n${i}`);
		expect(matchBitmap(ids, new Set(['n0', 'n9']))).toBe('AQI');
	});

	it('reads link endpoints', () => {
		expect(linkEndpoints('fd7a::1<->svc:api|virtual')).toEqual(['fd7a::1', 'svc:api']);
		expect(linkEndpoints('nope')).toBeNull();
	});
});
