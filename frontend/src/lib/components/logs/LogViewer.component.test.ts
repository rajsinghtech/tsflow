import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount } from 'svelte';
import { writable, type Writable } from 'svelte/store';
import type { NetworkLog } from '#lib/types';

const logs = vi.hoisted(() => ({ raw: null as unknown }));

vi.mock('#lib/utils', async () => ({
	...(await import('#lib/utils/format')),
	...(await import('#lib/utils/ip-utils')),
	...(await import('#lib/utils/protocol'))
}));

vi.mock('#lib/stores', () => {
	logs.raw = writable<NetworkLog[]>([]);
	const filters = writable({ search: '', trafficTypes: ['virtual'] as string[] });
	return {
		rawLogs: logs.raw,
		uiStore: Object.assign(writable({ selectedNodeId: null, selectedEdgeId: null }), { selectEdge: vi.fn() }),
		filteredNodes: writable([]),
		filteredEdges: writable([]),
		processedNetwork: writable({ nodes: [], links: [] }),
		filterStore: filters,
		debouncedFilterStore: filters,
		devices: writable([]),
		services: writable({}),
		primaryMatchedNodes: writable([]),
		hasStoredData: writable(true)
	};
});

import { filterStore, filteredNodes, primaryMatchedNodes, processedNetwork, uiStore } from '#lib/stores';
import LogViewer from './LogViewer.svelte';
import { appliedNarrowing, partialFlows } from '#lib/stores/partial-flows';

const windowLog: NetworkLog = {
	logged: '2026-10-25T19:00:00Z',
	nodeId: 'n1',
	start: '2026-10-25T16:00:00Z',
	end: '2026-10-25T19:00:00Z',
	virtualTraffic: [{ proto: 6, src: '100.64.0.1:443', dst: '100.64.0.2:5000', txBytes: 10, rxBytes: 5, txPkts: 1, rxPkts: 1 }],
	subnetTraffic: [],
	physicalTraffic: []
};

describe('LogViewer time column', () => {
	let target: HTMLDivElement;
	let component: ReturnType<typeof mount> | null = null;

	afterEach(async () => {
		if (component) await unmount(component);
		component = null;
		target?.remove();
	});

	it('says the time is the window end, not when the traffic happened', async () => {
		(logs.raw as import('svelte/store').Writable<NetworkLog[]>).set([windowLog]);
		target = document.createElement('div');
		document.body.appendChild(target);
		component = mount(LogViewer, { target, props: {} });
		await tick();

		const headers = [...target.querySelectorAll('th')].map((th) => th.textContent?.trim() ?? '');
		expect(headers[0]).toContain('Window end');
		expect(headers).not.toContain('Time');
		expect(target.querySelector('th')?.getAttribute('title')).toMatch(/window ends/);
		expect(target.textContent).toContain('Showing totals for the window');
		expect(target.textContent).not.toContain('Showing recent logs');
		expect(target.textContent).toMatch(/through \d/);
	});
});

describe('LogViewer filtering and cap', () => {
	let target: HTMLDivElement;
	let component: ReturnType<typeof mount> | null = null;
	const store = <T>(s: unknown) => s as Writable<T>;

	function group(nodeId: string, pairs: [string, number][]): NetworkLog {
		return {
			...windowLog,
			nodeId,
			virtualTraffic: pairs.map(([dst, txBytes]) => ({ proto: 6, src: nodeId, dst, txBytes, rxBytes: 0, txPkts: 1 }))
		};
	}

	async function render(raw: NetworkLog[]) {
		store<NetworkLog[]>(logs.raw).set(raw);
		target = document.createElement('div');
		document.body.appendChild(target);
		component = mount(LogViewer, { target, props: {} });
		await tick();
	}

	const flows = () => [...target.querySelectorAll('tbody tr')].map((tr) => tr.querySelectorAll('td')[2].textContent?.replace(/\s+/g, ' ').trim());
	const summary = () => target.querySelector('[data-testid="log-summary"]')?.textContent ?? '';

	afterEach(async () => {
		if (component) await unmount(component);
		component = null;
		target?.remove();
		store(filterStore).set({ search: '', trafficTypes: ['virtual'] });
		store(primaryMatchedNodes).set([]);
		store(filteredNodes).set([]);
		store(processedNetwork).set({ nodes: [], links: [] });
		store(uiStore).set({ selectedNodeId: null, selectedEdgeId: null });
		partialFlows.set(null);
		appliedNarrowing.set(null);
	});

	it('lists only the flows that match the search', async () => {
		store(filterStore).set({ search: 'web', trafficTypes: ['virtual'] });
		store(primaryMatchedNodes).set([{ id: '100.64.0.2', ips: ['100.64.0.2'] }]);
		await render([group('100.64.0.1', [['100.64.0.2', 30], ['100.64.0.3', 20]]), group('100.64.0.4', [['100.64.0.5', 10]])]);
		expect(flows()).toHaveLength(1);
		expect(flows()[0]).toContain('100.64.0.2');
		expect(summary()).toContain('1 of 1 entry');
	});

	it('finds a searched node that has no address', async () => {
		store(filterStore).set({ search: 'internet', trafficTypes: ['virtual'] });
		store(primaryMatchedNodes).set([{ id: 'internet', ips: [] }]);
		await render([group('100.64.0.1', [['internet', 30], ['100.64.0.3', 20]])]);
		expect(flows()).toHaveLength(1);
	});

	it('lists every peer of a searched hub past 200 sources', async () => {
		store(filterStore).set({ search: 'hub', trafficTypes: ['virtual'] });
		store(primaryMatchedNodes).set([{ id: 'hub', ips: [] }]);
		await render(Array.from({ length: 300 }, (_, i) => group(`peer-${i}`, [['hub', 100], ['other', 50]])));
		expect(flows()).toHaveLength(300);
		expect(flows().every((f) => f?.includes('hub'))).toBe(true);
		expect(summary()).toContain('300 of 300 entries');
	});

	it('sorts before capping and totals every row', async () => {
		await render(Array.from({ length: 600 }, (_, i) => group(`src-${i}`, [['dst', i + 1]])));
		expect(flows()).toHaveLength(500);
		expect(summary()).toContain('500 of 600 entries');
		expect(summary()).toContain('All matching');
		const tx = [...target.querySelectorAll('th button')].find((b) => b.textContent?.startsWith('TX')) as HTMLButtonElement;
		tx.click();
		await tick();
		tx.click();
		await tick();
		expect(flows()[0]).toContain('src-0');
	});

	it('keeps a selected connection or node that the search hides on the graph', async () => {
		const nodes = ['a', 'b', 'c'].map((id) => ({ id, ips: [] }));
		const link = { id: 'b<->c|virtual', source: 'b', target: 'c', originalSource: 'b', originalTarget: 'c' };
		store(processedNetwork).set({ nodes, links: [link] });
		store(filteredNodes).set(nodes.slice(0, 2));
		store(filterStore).set({ search: 'a', trafficTypes: ['virtual'] });
		store(uiStore).set({ selectedNodeId: null, selectedEdgeId: link.id });
		await render([group('a', [['b', 30]]), group('b', [['c', 20]])]);
		expect(flows()).toHaveLength(1);
		store(uiStore).set({ selectedNodeId: 'c', selectedEdgeId: null });
		await tick();
		expect(flows()).toHaveLength(1);
	});

	it('follows the My devices scope without a search', async () => {
		store(filterStore).set({ search: '', trafficTypes: ['virtual'], deviceScope: { owners: ['ada@example.com'], tags: [] } });
		store(primaryMatchedNodes).set([{ id: 'mine', ips: [] }]);
		await render([group('mine', [['x', 30]]), group('other', [['y', 20]])]);
		expect(flows()).toHaveLength(1);
		expect(summary()).toContain('1 of 1 entry');
	});

	it('shows only the selected node', async () => {
		store(processedNetwork).set({ nodes: [{ id: '100.64.0.3', ips: ['100.64.0.3'] }], links: [] });
		store(uiStore).set({ selectedNodeId: '100.64.0.3', selectedEdgeId: null });
		await render([group('100.64.0.1', [['100.64.0.2', 30], ['100.64.0.3', 20]])]);
		expect(flows()).toHaveLength(1);
		expect(flows()[0]).toContain('100.64.0.3');
	});

	it('labels a partial list', async () => {
		const all = Array.from({ length: 700 }, (_, i) => group(`src-${i}`, [['dst', i + 1], ['other', 1]]));
		store(filterStore).set({ search: 'dst', trafficTypes: ['virtual'] });
		store(primaryMatchedNodes).set([{ id: 'dst', ips: [] }]);
		partialFlows.set({ shown: 200, total: 700 });
		await render(all.slice(500));
		expect(summary()).toContain('200 of 700 entries');
		expect(summary()).toContain('Shown:');
	});

	it('applies the device scope', async () => {
		store(filterStore).set({ search: '', trafficTypes: ['virtual'], deviceScope: { owners: ['a@example.com'], tags: [] } });
		store(primaryMatchedNodes).set([{ id: 'mine', ips: [] }]);
		await render([group('mine', [['x', 2]]), group('theirs', [['y', 1]])]);
		expect(flows()).toHaveLength(1);
		expect(target.textContent).toContain('Showing flows of your devices');
	});

	it('keeps the loaded search while the next one loads', async () => {
		store(filterStore).set({ search: 'next', trafficTypes: ['virtual'] });
		appliedNarrowing.set({ search: 'prev', deviceScope: null });
		store(primaryMatchedNodes).set([{ id: 'prev', ips: [] }]);
		await render([group('prev', [['x', 2]])]);
		expect(flows()).toHaveLength(1);
	});
});
