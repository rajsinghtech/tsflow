import { get } from 'svelte/store';
import { tailscaleService } from '#lib/services';
import { ensureTailnetQuery } from '#lib/services/tailnet-query';
import { flowsDisabled } from './flows-off';

const LOOKUP_TIMEOUT_MS = 2500;
const PROBE_WINDOW_MS = 5 * 60 * 1000;

let lookup: Promise<boolean | null> | null = null;

// viewerOwnsDevices asks once per page load whether the signed-in viewer has
// any device on the current tailnet. Devices are listed whatever their
// traffic, so a short window and lookback keep the question cheap. Null means
// the answer didn't arrive in time.
export function viewerOwnsDevices(timeoutMs = LOOKUP_TIMEOUT_MS): Promise<boolean | null> {
	lookup ??= probe(timeoutMs);
	return lookup;
}

async function probe(timeoutMs: number): Promise<boolean | null> {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), timeoutMs);
	try {
		await ensureTailnetQuery();
		// Me has nothing to show on a tailnet without flow logs.
		if (get(flowsDisabled)) return false;
		const end = new Date();
		const summary = await tailscaleService.getViewerSummary(new Date(end.getTime() - PROBE_WINDOW_MS), end, {
			lookback: '1h',
			signal: controller.signal
		});
		return (summary.devices?.length ?? 0) > 0;
	} catch {
		return null;
	} finally {
		clearTimeout(timer);
	}
}

export function resetLandingLookupForTests() {
	lookup = null;
}
