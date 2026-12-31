import type { ServerGraph, ServerGraphDevice } from '#lib/services/tailscale-service';
import type { Device, NetworkLog, NetworkNode, TrafficEntry, TrafficType } from '#lib/types';
import { processNetworkLogs } from '#lib/utils/network-processor';
import type { RenderModel, RenderNode } from './aggregate';

type Services = Record<string, { name: string; addrs: string[]; tags?: string[] }>;
type Records = Record<string, { addrs: string[]; comment?: string }>;

// Builds graph nodes for devices the server described. Identity, names and
// tags come from the same processor a full graph uses; totals and ports come
// from the server, which saw every flow.
export function serverNodes(
	list: ServerGraphDevice[],
	devices: Device[],
	services: Services,
	records: Records
): Map<string, NetworkNode> {
	const build = (subset: ServerGraphDevice[]) => {
		const traffic: TrafficEntry[] = [];
		for (const device of subset) {
			for (const endpoint of device.endpoints ?? [device.id]) {
				traffic.push({ proto: 0, src: endpoint, dst: endpoint, txBytes: 0, txPkts: 0 });
			}
		}
		const log: NetworkLog = { logged: '', nodeId: '', start: '', end: '', virtualTraffic: traffic, subnetTraffic: [], physicalTraffic: [] };
		return processNetworkLogs([log], devices, services, records).nodes;
	};
	const built = new Map(build(list).map((node) => [node.id, node]));
	const out = new Map<string, NetworkNode>();
	for (const device of list) {
		// If the two sides resolved an endpoint differently, the server's id
		// wins, because its edges and later requests use that id.
		const node = built.get(device.id) ?? build([device])[0];
		if (node) out.set(device.id, withServerTotals({ ...node, id: device.id }, device));
	}
	return out;
}

export function withServerTotals(node: NetworkNode, device: ServerGraphDevice): NetworkNode {
	return {
		...node,
		txBytes: device.txBytes,
		rxBytes: device.rxBytes,
		totalBytes: device.txBytes + device.rxBytes,
		connections: device.connections,
		incomingPorts: new Set(device.ports ?? [])
	};
}

function byKindThenLabel(left: RenderNode, right: RenderNode): number {
	if (left.kind !== right.kind) return left.kind === 'group' ? -1 : 1;
	const byLabel = left.label.localeCompare(right.label, undefined, { numeric: true });
	return byLabel || left.id.localeCompare(right.id);
}

// serverRenderModel turns a grouped server graph into the model the large
// graph draws. Open groups are replaced by their members.
export function serverRenderModel(graph: ServerGraph, nodes: Map<string, NetworkNode>): RenderModel {
	const renderNodes: RenderNode[] = [];
	let groupCount = 0;
	for (const group of graph.groups ?? []) {
		if (group.expanded) continue;
		groupCount++;
		renderNodes.push({
			id: group.id,
			kind: 'group',
			label: group.label,
			sublabel: `${group.memberCount.toLocaleString()} devices`,
			totalBytes: group.totalBytes,
			connections: group.connections,
			memberCount: group.memberCount,
			memberIds: [],
			groupKind: group.kind
		});
	}
	for (const device of graph.devices) {
		const node = nodes.get(device.id);
		if (!node) continue;
		renderNodes.push({
			id: node.id,
			kind: 'device',
			label: node.displayName || node.id,
			sublabel: [node.user, node.ip || node.ips?.[0] || ''].filter(Boolean).join(' · '),
			totalBytes: node.totalBytes,
			connections: node.connections,
			memberCount: 1,
			memberIds: [node.id],
			deviceId: node.id
		});
	}
	renderNodes.sort(byKindThenLabel);
	return {
		nodes: renderNodes,
		edges: (graph.edges ?? []).map((edge) => ({
			id: `${edge.source}<->${edge.target}|${edge.trafficType}`,
			source: edge.source,
			target: edge.target,
			txBytes: edge.txBytes,
			rxBytes: edge.rxBytes,
			totalBytes: edge.txBytes + edge.rxBytes,
			trafficType: edge.trafficType as TrafficType
		})),
		deviceCount: graph.stats?.totalNodes ?? graph.devices.length,
		groupCount
	};
}

// The same graph with every group closed.
export function collapsedServerGraph(graph: ServerGraph): ServerGraph {
	if (!(graph.groups ?? []).some((group) => group.expanded)) return graph;
	return {
		...graph,
		groups: graph.groups!.map((group) => ({ ...group, expanded: false })),
		devices: graph.devices.filter((device) => !device.group),
		edges: graph.collapsedEdges ?? []
	};
}

// matchBitmap encodes which directory entries matched, one bit per entry in
// directory order, so a broad search still fits in a query string.
export function matchBitmap(ids: readonly string[], matched: ReadonlySet<string>): string {
	const bytes = new Uint8Array(Math.ceil(ids.length / 8));
	ids.forEach((id, i) => {
		if (matched.has(id)) bytes[i >> 3] |= 1 << (i & 7);
	});
	let end = bytes.length;
	while (end > 0 && bytes[end - 1] === 0) end--;
	let binary = '';
	for (let i = 0; i < end; i++) binary += String.fromCharCode(bytes[i]);
	return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

// Endpoints of a link id built as `${a}<->${b}|${type}`.
export function linkEndpoints(id: string): [string, string] | null {
	const bar = id.lastIndexOf('|');
	const pair = bar < 0 ? id : id.slice(0, bar);
	const sep = pair.indexOf('<->');
	if (sep <= 0) return null;
	return [pair.slice(0, sep), pair.slice(sep + 3)];
}
