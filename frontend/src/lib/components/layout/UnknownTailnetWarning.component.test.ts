import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount, type Component } from 'svelte';
import { writable, type Writable } from 'svelte/store';

vi.mock('#lib/stores/tailnet-store', () => ({
	unknownTailnetId: writable<string | null>(null),
	selectedTailnetId: writable<string | null>('home'),
	currentTailnet: writable({ id: 'home', displayName: 'Home', poller: { running: true } }),
	refreshTailnetStatus: vi.fn(async () => {})
}));

import UnknownTailnetWarning from './UnknownTailnetWarning.svelte';
import FlowsOff from '#lib/components/timeline/FlowsOff.svelte';
import { currentTailnet, unknownTailnetId } from '#lib/stores/tailnet-store';
import { auditAllowed } from '#lib/stores/viewer-store';

let target: HTMLDivElement;
let component: ReturnType<typeof mount> | null = null;

async function render(c: Component) {
	target = document.createElement('div');
	document.body.appendChild(target);
	component = mount(c, { target, props: {} });
	await tick();
}

afterEach(async () => {
	if (component) await unmount(component);
	component = null;
	target?.remove();
	unknownTailnetId.set(null);
	auditAllowed.set(false);
});

describe('UnknownTailnetWarning', () => {
	it('names the missing and the shown tailnet until dismissed', async () => {
		await render(UnknownTailnetWarning);
		expect(target.querySelector('[role="alert"]')).toBeNull();
		unknownTailnetId.set('nope');
		await tick();
		const text = target.querySelector('[role="alert"]')?.textContent ?? '';
		expect(text).toContain('nope');
		expect(text).toContain('Home');
		target.querySelector('button')?.click();
		await tick();
		expect(target.querySelector('[role="alert"]')).toBeNull();
	});
});

describe('FlowsOff', () => {
	it('links to the audit log only for audit viewers', async () => {
		await render(FlowsOff);
		expect(target.textContent).toContain('Flow logs are off for this tailnet');
		expect(target.textContent).toContain('Home');
		expect(target.querySelector('a')).toBeNull();
		auditAllowed.set(true);
		await tick();
		expect(target.textContent).toContain('audit only');
		expect(target.querySelector('a')?.getAttribute('href')).toBe('/audit?tailnet=home');
	});

	it('shows why the tailnet failed to start', async () => {
		const current = currentTailnet as unknown as Writable<unknown>;
		current.set({ id: 'home', displayName: 'Home', poller: { running: false, lastError: 'token file missing' } });
		await render(FlowsOff);
		expect(target.textContent).toContain("Can't connect to Home");
		expect(target.querySelector('[data-testid="flows-off-error"]')?.textContent).toBe('token file missing');
		current.set({ id: 'home', displayName: 'Home', poller: { running: true } });
		await tick();
		expect(target.textContent).toContain('Flow logs are off');
	});
});
