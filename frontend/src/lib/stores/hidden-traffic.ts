import { writable } from 'svelte/store';
import type { DeviceScope, TrafficType } from '#lib/types';

export interface HiddenTrafficFilters {
	search: string;
	trafficTypes: TrafficType[];
	deviceScope: DeviceScope | null;
}

// Where the lookup for matches in switched-off traffic types stands.
// 'local' means the loaded graph holds every type, so the caller can look
// there itself.
export type HiddenTraffic =
	| { state: 'local' }
	| { state: 'loading' }
	| { state: 'error' }
	| { state: 'found'; types: TrafficType[] };

export type HiddenTrafficFinder = (filters: HiddenTrafficFilters, signal: AbortSignal) => Promise<TrafficType[]> | null;

export const hiddenTraffic = writable<HiddenTraffic>({ state: 'local' });

let finder: HiddenTrafficFinder | null = null;
let controller: AbortController | null = null;

export function setHiddenTrafficFinder(next: HiddenTrafficFinder | null) {
	finder = next;
}

// Looks for matches in the traffic types the graph did not load. Returns a
// function that cancels the lookup.
export function findHiddenTraffic(filters: HiddenTrafficFilters): () => void {
	controller?.abort();
	const current = (controller = new AbortController());
	const lookup = finder?.(filters, current.signal) ?? null;
	if (!lookup) {
		hiddenTraffic.set({ state: 'local' });
		return () => {};
	}
	hiddenTraffic.set({ state: 'loading' });
	lookup.then(
		(types) => {
			if (!current.signal.aborted) hiddenTraffic.set({ state: 'found', types });
		},
		(err) => {
			if (current.signal.aborted) return;
			console.error('Failed to check other traffic types:', err);
			hiddenTraffic.set({ state: 'error' });
		}
	);
	return () => current.abort();
}
