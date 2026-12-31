import type { TrafficType } from '#lib/types';

const TRAFFIC_TYPES: TrafficType[] = ['virtual', 'subnet', 'exit', 'physical'];

// The traffic types one graph load asks the server for. null asks for all.
export type TrafficTypeScope = TrafficType[] | null;

// trafficTypeScope is what to request for the active filter. With no type
// active it asks for all, so the empty graph can offer the types that have
// traffic. The order is fixed so equal filters share a URL.
export function trafficTypeScope(active: readonly TrafficType[]): TrafficTypeScope {
	const scope = TRAFFIC_TYPES.filter((type) => active.includes(type));
	return scope.length === 0 ? null : scope;
}

// Types outside `scope`.
export function missingTypes(scope: TrafficTypeScope): TrafficType[] {
	return scope ? TRAFFIC_TYPES.filter((type) => !scope.includes(type)) : [];
}

// scopeCovers reports whether data loaded for `loaded` holds every type
// that `wanted` needs.
export function scopeCovers(loaded: TrafficTypeScope, wanted: TrafficTypeScope): boolean {
	if (loaded === null) return true;
	if (wanted === null) return TRAFFIC_TYPES.every((type) => loaded.includes(type));
	return wanted.every((type) => loaded.includes(type));
}
