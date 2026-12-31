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
import { goto } from '$app/navigation';
import { uiStore } from '#lib/stores/ui-store';
import { filterStore } from '#lib/stores/filter-store';
import { filteredNodes, searchMatchedNodeIds } from '#lib/stores/network-store';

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

const peer = () => target.querySelector<HTMLButtonElement>('li button')!;
const close = () => target.querySelector<HTMLButtonElement>('[aria-label="Clear selection"]');

beforeEach(() => {
	vi.clearAllMocks();
	getDeviceTimeline.mockImplementation(async (id: string) => ({
		hostname: id,
		buckets: [],
		peers: [{ peerId: '10.0.0.2', hostname: 'peer', totalBytes: 10, flowCount: 1 }]
	}));
	(filteredNodes as unknown as Writable<unknown>).set([{ id: 'a' }]);
	(searchMatchedNodeIds as unknown as Writable<Set<string>>).set(new Set(['a']));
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

describe('DeviceTimeline navigation', () => {
	it('follows a peer and moves a search that hides it', async () => {
		filterStore.restoreSearch('a');
		await render();
		peer().click();
		expect(get(uiStore).selectedNodeId).toBe('svc:peer');
		expect(get(filterStore).search).toBe('peer');
	});

	it('moves the search to a peer shown only as a neighbor', async () => {
		(filteredNodes as unknown as Writable<unknown>).set([{ id: 'a' }, { id: 'svc:peer', ips: ['10.0.0.2'] }]);
		filterStore.restoreSearch('a');
		await render();
		peer().click();
		expect(get(filterStore).search).toBe('peer');
	});

	it('keeps a search the peer matches, a port filter, and no search', async () => {
		await render();
		for (const [search, matched] of [['e', true], ['port:443', false], ['', false]] as const) {
			uiStore.selectNode('a');
			filterStore.restoreSearch(search);
			(searchMatchedNodeIds as unknown as Writable<Set<string>>).set(new Set(matched ? ['svc:peer'] : []));
			flushSync();
			peer().click();
			expect(get(filterStore).search).toBe(search);
		}
	});

	it('clears the selection', async () => {
		await render();
		close()?.click();
		expect(get(uiStore).selectedNodeId).toBeNull();
	});

	it('opens the graph from the Me page', async () => {
		await render({ nodeId: 'a', scoped: true });
		expect(close()).toBeNull();
		peer().click();
		expect(goto).toHaveBeenCalledWith('/?q=peer&device=10.0.0.2');
	});
});
