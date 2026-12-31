import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { writable } from 'svelte/store';

vi.mock('#lib/stores/server-graph-store', () => ({
	groupedView: writable(null),
	narrowState: writable({ state: 'idle' }),
	narrowServerGraph: vi.fn()
}));
vi.mock('./FullNetworkGraph.svelte', () => ({ default: () => {} }));
vi.mock('./LargeNetworkGraph.svelte', () => ({ default: () => {} }));
vi.mock('./NoMatches.svelte', () => ({
	default: (anchor: Comment) => anchor.before(Object.assign(document.createElement('p'), { textContent: 'empty state' }))
}));

import { narrowState } from '#lib/stores/server-graph-store';
import NetworkGraph from './NetworkGraph.svelte';

let target: HTMLDivElement;
let component: ReturnType<typeof mount>;

function render() {
	target = document.createElement('div');
	document.body.appendChild(target);
	component = mount(NetworkGraph, { target, props: { nodes: [], edges: [] } });
	flushSync();
}

afterEach(async () => {
	await unmount(component);
	target.remove();
	narrowState.set({ state: 'idle' });
});

describe('NetworkGraph', () => {
	it('shows the empty state for a settled search', () => {
		render();
		expect(target.textContent).toContain('empty state');
	});

	it('hides the empty state while a search loads or after it fails', () => {
		narrowState.set({ state: 'loading' });
		render();
		expect(target.textContent).toContain('Loading matching devices');
		expect(target.textContent).not.toContain('empty state');
		narrowState.set({ state: 'error', message: 'down' });
		flushSync();
		expect(target.textContent).toContain('Retry');
		expect(target.textContent).not.toContain('empty state');
	});
});
