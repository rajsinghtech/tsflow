import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount } from 'svelte';
import { writable } from 'svelte/store';

const stores = vi.hoisted(() => ({
	commits: [] as unknown[],
	source: null as unknown,
	coverage: null as unknown,
	window: null as unknown
}));

vi.mock('#lib/stores/data-source-store', () => {
	stores.source = writable({
		followLatest: false,
		selectedStart: new Date('2026-10-04T14:00:00Z'),
		selectedEnd: new Date('2026-10-04T20:00:00Z')
	});
	return { dataSourceStore: stores.source };
});
vi.mock('#lib/stores/traffic-shape', () => {
	stores.coverage = writable({
		start: Date.parse('2026-10-05T00:00:00Z'),
		end: Date.parse('2026-10-07T12:00:00Z')
	});
	stores.window = writable({ kind: 'none', reason: 'before-start' });
	return { storedCoverage: stores.coverage, windowCoverage: stores.window };
});
vi.mock('#lib/stores/time-range-history', () => ({
	commitIntent: (intent: unknown) => stores.commits.push(intent)
}));
vi.mock('./time-range-url', async (original) => ({
	...(await original<typeof import('./time-range-url')>()),
	loadTimeZone: () => 'utc'
}));

import EmptyRange from './EmptyRange.svelte';

describe('EmptyRange', () => {
	let target: HTMLDivElement;
	let component: ReturnType<typeof mount> | null = null;

	afterEach(async () => {
		if (component) await unmount(component);
		component = null;
		target?.remove();
	});

	it('explains the empty range, names the stored range and jumps to the latest data', async () => {
		target = document.createElement('div');
		document.body.appendChild(target);
		component = mount(EmptyRange, { target, props: {} });
		await tick();

		const status = document.querySelector('[data-testid="empty-range"]');
		expect(status?.textContent).toContain('No data in this range');
		expect(status?.textContent).toContain('This range ends before stored data starts.');
		expect(status?.textContent).toContain('Stored data: Oct 5, 12:00 AM – Oct 7, 12:00 PM');

		const jump = [...document.querySelectorAll('button')].find((button) => button.textContent?.trim() === 'Jump to latest data');
		expect(jump).toBeTruthy();
		jump?.click();
		expect(stores.commits).toEqual([{ kind: 'sliding', windowMs: 6 * 60 * 60 * 1000 }]);
	});

	it('says the poll is failing instead of blaming the range', async () => {
		const source = stores.source as import('svelte/store').Writable<Record<string, unknown>>;
		source.update((s) => ({
			...s,
			pollerStatus: { lastError: 'poll chunk 1/48 failed: HTTP 403: {"message": "API token invalid"}' }
		}));
		target = document.createElement('div');
		document.body.appendChild(target);
		component = mount(EmptyRange, { target, props: {} });
		await tick();

		const status = document.querySelector('[data-testid="empty-range"]');
		expect(status?.textContent).toContain("Can't fetch flow logs");
		expect(status?.textContent).toContain('rejected the credentials');
		expect(status?.textContent).not.toContain('No data in this range');
		expect(document.querySelector('[data-testid="poll-error"]')?.textContent).toContain('HTTP 403');

		source.update((s) => ({ ...s, pollerStatus: null }));
		await tick();
		expect(status?.textContent).toContain('No data in this range');
	});

	it('says a backlog is replaying', async () => {
		const coverage = stores.window as import('svelte/store').Writable<unknown>;
		coverage.set({ kind: 'none', reason: 'backlog', backlog: { start: 0, end: 1 } });
		target = document.createElement('div');
		document.body.appendChild(target);
		component = mount(EmptyRange, { target, props: {} });
		await tick();
		const status = document.querySelector('[data-testid="empty-range"]');
		expect(status?.textContent).toContain('Backlog replaying');
		expect(status?.textContent).toContain('still being ingested');
	});
});
