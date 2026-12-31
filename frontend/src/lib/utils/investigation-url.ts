import type { TrafficType } from '#lib/types';

// The parts of a Traffic view that travel in a link, beside tailnet and range.
export interface Investigation {
	search: string;
	nodeId: string | null;
	edgeId: string | null;
	// Null leaves the viewer's own traffic types alone.
	trafficTypes: TrafficType[] | null;
}

const TYPES: TrafficType[] = ['virtual', 'subnet', 'exit', 'physical'];
const KEYS = ['q', 'device', 'edge', 'types'];

export function hasInvestigation(params: URLSearchParams): boolean {
	return KEYS.some((key) => params.has(key));
}

function decodeTypes(raw: string | null): TrafficType[] | null {
	if (raw === null) return null;
	const value = raw.trim().toLowerCase();
	if (value === 'none') return [];
	const wanted = new Set(value.split(',').map((part) => part.trim()));
	const types = TYPES.filter((type) => wanted.has(type));
	return types.length > 0 ? types : null;
}

export function encodeTypes(types: readonly TrafficType[]): string {
	return TYPES.filter((type) => types.includes(type)).join(',') || 'none';
}

export function decodeInvestigation(params: URLSearchParams): Investigation {
	const nodeId = params.get('device')?.trim() || null;
	return {
		search: params.get('q')?.trim() ?? '',
		nodeId,
		edgeId: nodeId ? null : params.get('edge')?.trim() || null,
		trafficTypes: decodeTypes(params.get('types'))
	};
}

// encodeInvestigation writes the investigation over params and keeps the rest.
export function encodeInvestigation(params: URLSearchParams, state: Investigation): URLSearchParams {
	const next = new URLSearchParams(params);
	const put = (key: string, value: string | null) => {
		if (value) next.set(key, value);
		else next.delete(key);
	};
	put('q', state.search.trim());
	put('device', state.nodeId);
	put('edge', state.nodeId ? null : state.edgeId);
	put('types', state.trafficTypes ? encodeTypes(state.trafficTypes) : null);
	return next;
}

interface LinkableDevice {
	id?: string;
	addresses?: string[];
	hostname?: string;
	name?: string;
}

interface LinkableNode {
	id: string;
	ips?: string[];
	displayName?: string;
	device?: LinkableDevice;
}

// Everything configured on the tailnet, with or without traffic in the window.
export interface LinkDirectory {
	devices?: readonly LinkableDevice[];
	services?: Record<string, { name?: string; addrs?: string[] }>;
	records?: Record<string, { addrs?: string[] }>;
}

function serviceNodeId(key: string): string {
	return key.startsWith('svc:') ? key : `svc:${key}`;
}

function directoryNodes(directory: LinkDirectory): LinkableNode[] {
	const out: LinkableNode[] = [];
	const claimed = new Set<string>();
	const claim = (node: LinkableNode) => {
		for (const ip of node.ips ?? []) claimed.add(ip);
		out.push(node);
	};
	for (const device of directory.devices ?? []) {
		if (device.id && device.addresses?.length) {
			claim({ id: device.id, ips: device.addresses, displayName: device.name?.split('.')[0], device });
		}
	}
	for (const [key, service] of Object.entries(directory.services ?? {})) {
		claim({ id: serviceNodeId(key), ips: service.addrs ?? [], displayName: key.replace(/^svc:/, '') });
	}
	for (const [key, record] of Object.entries(directory.records ?? {})) {
		claim({ id: `record:${key}`, ips: record.addrs ?? [], displayName: key });
	}
	// Devices without addresses are placeholders for unnamed flow endpoints.
	for (const device of directory.devices ?? []) {
		if (device.id && !device.addresses?.length && !claimed.has(device.id)) out.push({ id: device.id, device });
	}
	return out;
}

// resolveLinkedNode finds the graph node a link names. Links written by the
// app carry the node id. Older and hand-written ones may carry a device id,
// an address, or a hostname. The directory makes the answer independent of
// the window: a hostname shared by two devices resolves to none, even when
// only one of them has traffic.
export function resolveLinkedNode(nodes: readonly LinkableNode[], wanted: string, directory: LinkDirectory = {}): string | null {
	const known = directoryNodes(directory);
	const all = [...nodes, ...known];
	const exact =
		all.find((node) => node.id === wanted) ??
		all.find((node) => node.device?.id === wanted) ??
		all.find((node) => node.ips?.includes(wanted) || node.device?.addresses?.includes(wanted));
	if (exact) return exact.id;
	const name = wanted.toLowerCase();
	const named = new Set<string>();
	for (const node of all) {
		if ([node.displayName, node.device?.hostname, node.device?.name].some((value) => value?.toLowerCase() === name)) {
			named.add(node.id);
		}
	}
	return named.size === 1 ? [...named][0] : null;
}

// storedNodeId maps a service or record node id to the address its flows are
// stored under. Other ids pass through.
export function storedNodeId(id: string, directory: LinkDirectory): string {
	for (const [key, service] of Object.entries(directory.services ?? {})) {
		if (serviceNodeId(key) === id && service.addrs?.length) return service.addrs[0];
	}
	if (id.startsWith('record:')) return directory.records?.[id.slice('record:'.length)]?.addrs?.[0] ?? id;
	return id;
}

// deviceLink opens the Traffic page on one device. It keeps the tailnet and
// range of the current address, and the query string marks it as a deep link
// so the landing redirect leaves it alone.
export function deviceLink(currentSearch: string, nodeId: string, search: string): string {
	const params = encodeInvestigation(new URLSearchParams(currentSearch), {
		search,
		nodeId,
		edgeId: null,
		trafficTypes: null
	});
	return `/?${params.toString()}`;
}
