import { beforeEach, describe, expect, it, vi } from 'vitest';

const getViewerSummary = vi.hoisted(() => vi.fn());
vi.mock('#lib/services', () => ({ tailscaleService: { getViewerSummary } }));
vi.mock('#lib/services/tailnet-query', () => ({ ensureTailnetQuery: async () => {} }));

import { flowsDisabled } from './flows-off';
import { resetLandingLookupForTests, viewerOwnsDevices } from './landing-store';

beforeEach(() => {
	getViewerSummary.mockReset();
	resetLandingLookupForTests();
	flowsDisabled.set(false);
});

describe('viewerOwnsDevices', () => {
	it('answers from the device list and asks once', async () => {
		getViewerSummary.mockResolvedValue({ devices: [{ nodeId: 'n1' }] });
		expect(await viewerOwnsDevices()).toBe(true);
		expect(await viewerOwnsDevices()).toBe(true);
		expect(getViewerSummary).toHaveBeenCalledTimes(1);
	});

	it('is false with no devices', async () => {
		getViewerSummary.mockResolvedValue({ devices: [] });
		expect(await viewerOwnsDevices()).toBe(false);
	});

	it('is null when the lookup fails or times out', async () => {
		getViewerSummary.mockRejectedValue(new Error('down'));
		expect(await viewerOwnsDevices()).toBeNull();
		resetLandingLookupForTests();
		getViewerSummary.mockImplementation(
			(_s: Date, _e: Date, o: { signal: AbortSignal }) =>
				new Promise((_, reject) => o.signal.addEventListener('abort', () => reject(new Error('aborted'))))
		);
		expect(await viewerOwnsDevices(10)).toBeNull();
	});

	it('is false without asking on a tailnet with no flow logs', async () => {
		flowsDisabled.set(true);
		expect(await viewerOwnsDevices()).toBe(false);
		expect(getViewerSummary).not.toHaveBeenCalled();
	});
});
