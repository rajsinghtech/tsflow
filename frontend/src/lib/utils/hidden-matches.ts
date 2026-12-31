import type { DeviceScope, NetworkLink, NetworkNode, TrafficType } from '#lib/types';
import { nodeMatchesDeviceScope } from './device-scope';
import { nodeMatchesSearch } from './node-search';
import { parsePortQuery, portMatches } from './search-query';

const ORDER: TrafficType[] = ['virtual', 'subnet', 'exit', 'physical'];

export const TRAFFIC_TYPE_LABELS: Record<TrafficType, string> = {
	virtual: 'Virtual',
	subnet: 'Subnet',
	exit: 'Exit Node',
	physical: 'Physical'
};

// hiddenMatchTypes lists the switched-off traffic types that hold connections
// the current search and device scope would show.
export function hiddenMatchTypes(
	network: { nodes: NetworkNode[]; links: NetworkLink[] },
	filters: { search: string; trafficTypes: TrafficType[]; deviceScope: DeviceScope | null }
): TrafficType[] {
	const on = new Set(filters.trafficTypes);
	const ports = parsePortQuery(filters.search);
	const matched = new Set<string>();
	for (const node of network.nodes) {
		if (nodeMatchesDeviceScope(node, filters.deviceScope) && (ports || nodeMatchesSearch(node, filters.search))) {
			matched.add(node.id);
		}
	}
	const found = new Set<TrafficType>();
	for (const link of network.links) {
		if (on.has(link.trafficType) || found.has(link.trafficType)) continue;
		if (ports && !portMatches(ports, link.ports)) continue;
		if (matched.has(link.source) || matched.has(link.target)) found.add(link.trafficType);
	}
	// Physical transport carries the same bytes again, so it is only offered
	// when nothing else matches.
	if (found.size > 1) found.delete('physical');
	return ORDER.filter((type) => found.has(type));
}

export function trafficTypeList(types: TrafficType[]): string {
	const labels = types.map((type) => TRAFFIC_TYPE_LABELS[type]);
	return labels.length > 1 ? `${labels.slice(0, -1).join(', ')} and ${labels[labels.length - 1]}` : (labels[0] ?? '');
}
