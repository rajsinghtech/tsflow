import { afterEach, describe, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync, mount, unmount } from 'svelte';
import { writable } from 'svelte/store';

vi.mock('#lib/stores/server-graph-store', () => ({
	detailState: writable({ state: 'idle' }),
	syncSelection: vi.fn()
}));

import { detailState, syncSelection } from '#lib/stores/server-graph-store';
import GraphDetailGate from './GraphDetailGate.svelte';

let target: HTMLDivElement;
let component: ReturnType<typeof mount>;

function render() {
	target = document.createElement('div');
	document.body.appendChild(target);
	const children = createRawSnippet(() => ({ render: () => '<div>panel</div>' }));
	component = mount(GraphDetailGate, { target, props: { children, notice: true } });
	flushSync();
}

afterEach(async () => {
	await unmount(component);
	target.remove();
	detailState.set({ state: 'idle' });
});

describe('GraphDetailGate', () => {
	it('renders only the panel for a complete graph', () => {
		render();
		expect(target.textContent).toBe('panel');
	});

	it('holds the panel back while loading and offers a retry on failure', () => {
		detailState.set({ state: 'loading' });
		render();
		expect(target.textContent).toContain('Loading connections');
		expect(target.textContent).not.toContain('panel');
		detailState.set({ state: 'error', message: 'boom' });
		flushSync();
		target.querySelector('button')!.click();
		expect(syncSelection).toHaveBeenCalledWith(true);
	});
});
