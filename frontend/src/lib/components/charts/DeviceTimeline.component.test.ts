import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { get, writable, type Writable } from 'svelte/store';

const getDeviceTimeline = vi.hoisted(() => vi.fn());
vi.mock('#lib/services', () => ({ tailscaleService: { getDeviceTimeline } }));
vi.mock('#lib/utils', () => ({ formatBytes: (n: number) => `${n} B` }));
vi.mock('#lib/stores/tailnet-store', () => ({ selectedTailnetId: writable(null) }));
vi.mock('#lib/stores/data-source-store', () => ({
	queryTimeWindow: writable({ start: new Date('2026-03-10T12:00:00Z'), end: new Date('2026-03-10T13:00:00Z') })
}));
vi.mock('#lib/stores/network-store', () => ({
	filteredNodes: writable([{ id: 'a' }]),
	processedNetwork: writable({ nodes: [{ id: 'a' }, { id: 'svc:peer', ip: '10.0.0.2', ips: ['10.0.0.2'] }] }),
	services: writable({ 'svc:idle': { name: 'svc:idle', addrs: ['10.0.0.3'] } }),
	records: writable({}),
	devices: writable([]),
	searchMatchedNodeIds: writable(new Set<string>())
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

import DeviceTimeline from './DeviceTimeline.svelte';
import { uiStore } from '#lib/stores/ui-store';
import { filterStore } from '#lib/stores/filter-store';
import { filteredNodes } from '#lib/stores/network-store';

let target: HTMLDivElement;
let component: ReturnType<typeof mount> | null = null;

async function render(props: { nodeId?: string; scoped?: boolean } = {}) {
	target = document.createElement('div');
	document.body.appendChild(target);
	component = mount(DeviceTimeline, { target, props });
	for (let i = 0; i < 4; i++) {
		await Promise.resolve();
		flushSync();
	}
}

beforeEach(() => {
	vi.clearAllMocks();
	getDeviceTimeline.mockImplementation(async (id: string) => ({
		hostname: id,
		buckets: [],
		peers: [{ peerId: '10.0.0.2', hostname: 'peer', totalBytes: 10, flowCount: 1 }]
	}));
	(filteredNodes as unknown as Writable<unknown>).set([{ id: 'a' }]);
	filterStore.reset();
	uiStore.selectNode('a');
});
afterEach(async () => {
	if (component) await unmount(component);
	component = null;
	target?.remove();
});

describe('DeviceTimeline lookup', () => {
	it('queries the stored address of a service that filters hide', async () => {
		uiStore.selectNode('svc:peer');
		await render();
		expect(getDeviceTimeline.mock.lastCall?.[0]).toBe('10.0.0.2');
		uiStore.selectNode('svc:idle');
		flushSync();
		expect(getDeviceTimeline.mock.lastCall?.[0]).toBe('10.0.0.3');
		expect(get(uiStore).selectedNodeId).toBe('svc:idle');
	});
});
