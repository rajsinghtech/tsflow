import { writable } from 'svelte/store';
import type { DeviceScope } from '#lib/types';

// Set while the log table holds only the largest flows of the view.
export interface PartialFlows {
	shown: number;
	total: number;
}

export const partialFlows = writable<PartialFlows | null>(null);

// The search and scope the loaded flows were fetched for. Null when every
// flow is loaded and the live filters apply.
export const appliedNarrowing = writable<{ search: string; deviceScope: DeviceScope | null } | null>(null);
