import { describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';

const api = vi.hoisted(() => ({
	getDevices: vi.fn(async () => []),
	getServicesRecords: vi.fn(async () => ({ services: {}, records: {} })),
	getAggregatedFlows: vi.fn(async () => ({ flows: [], metadata: {} })),
	getDataRange: vi.fn(async () => ({ earliest: '', latest: '', count: 0 }))
}));
vi.mock('#lib/services', () => ({ tailscaleService: api }));

import './ui-store';
import { clearNetworkData, lastUpdated, loadNetworkData, networkLoaded } from './network-store';

describe('networkLoaded', () => {
	it('tracks the graph load apart from lastUpdated', async () => {
		vi.spyOn(console, 'error').mockImplementation(() => {});
		lastUpdated.set(new Date());
		expect(get(networkLoaded)).toBe(false);
		api.getDevices.mockRejectedValueOnce(new Error('down'));
		await loadNetworkData();
		expect(get(networkLoaded)).toBe(false);
		clearNetworkData();
		await loadNetworkData();
		expect(get(networkLoaded)).toBe(true);
		clearNetworkData();
		expect(get(networkLoaded)).toBe(false);
	});
});
