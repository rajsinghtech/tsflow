import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { get, writable } from 'svelte/store';

vi.mock('#lib/stores/network-store', () => ({
	processedNetwork: writable({
		nodes: [
			{ id: 'router', displayName: 'router', ips: [] },
			{ id: 'internet', displayName: 'internet', ips: [] }
		],
		links: [{ source: 'router', target: 'internet', trafficType: 'exit', ports: new Set([443]) }]
	})
}));

import NoMatches from './NoMatches.svelte';
import { filterStore } from '#lib/stores/filter-store';
import { setHiddenTrafficFinder } from '#lib/stores/hidden-traffic';

let target: HTMLDivElement;
let component: ReturnType<typeof mount> | null = null;
const button = (text: string) => [...target.querySelectorAll('button')].find((b) => b.textContent?.trim() === text);

function render() {
	target = document.createElement('div');
	document.body.appendChild(target);
	component = mount(NoMatches, { target, props: {} });
	flushSync();
}

beforeEach(() => filterStore.reset());
afterEach(async () => {
	setHiddenTrafficFinder(null);
	if (component) await unmount(component);
	component = null;
	target?.remove();
});

describe('NoMatches', () => {
	it('offers the switched-off type that holds a match', () => {
		filterStore.restoreSearch('internet');
		render();
		expect(target.textContent).toContain('Nothing matches "internet"');
		button('Show Exit Node')?.click();
		expect(get(filterStore).trafficTypes).toContain('exit');
	});

	it('clears a search that matches nothing anywhere', () => {
		filterStore.restoreSearch('nope');
		render();
		expect(target.textContent).toContain('Try a shorter search');
		button('Clear search')?.click();
		expect(get(filterStore).search).toBe('');
	});

	it('waits for switched-off types that were not loaded', async () => {
		let answer: (types: ['physical']) => void = () => {};
		setHiddenTrafficFinder(() => new Promise((resolve) => (answer = resolve)));
		filterStore.restoreSearch('nope');
		render();
		expect(target.textContent).toContain('Checking switched-off traffic types');
		expect(target.textContent).not.toContain('Try a shorter search');
		answer(['physical']);
		await Promise.resolve();
		await Promise.resolve();
		flushSync();
		expect(button('Show Physical')).toBeDefined();
	});

	it('explains an empty traffic type selection', () => {
		filterStore.setTrafficTypes([]);
		render();
		expect(target.textContent).toContain('No traffic types selected');
	});
});
