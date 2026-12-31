import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import '#lib/stores/ui-store';
import { clearPolicyData, renderPolicy, runQuery } from '#lib/stores/policy-store';
import { fixtureDirectory, grantPolicy } from '#lib/policy-engine/fixtures';
import AccessQuery from './AccessQuery.svelte';

let target: HTMLDivElement;
let component: ReturnType<typeof mount> | null = null;

function show(src: string, dst: string) {
	renderPolicy(JSON.stringify(grantPolicy(src, dst, ['443'])));
	target = document.createElement('div');
	document.body.appendChild(target);
	component = mount(AccessQuery, { target });
	flushSync();
}

beforeEach(() => {
	clearPolicyData();
	vi.stubGlobal('fetch', async (url: string) =>
		new Response(JSON.stringify(String(url).includes('/devices') ? { devices: fixtureDirectory.devices } : { tailnets: [], services: {} }))
	);
});

afterEach(async () => {
	if (component) await unmount(component);
	component = null;
	target?.remove();
	vi.unstubAllGlobals();
});

describe('AccessQuery', async () => {
	it('shows a query started from a link and resolves it through the device list', async () => {
		show('group:eng', 'tag:db');
		runQuery('100.64.0.1', 'outbound');
		await vi.waitFor(() => {
			flushSync();
			expect(target.textContent).toContain('group:eng → tag:db');
		});
		expect(target.querySelector('input')!.value).toBe('100.64.0.1');
		expect(target.textContent).toContain('ports: 443');
		expect(target.textContent).not.toContain('Partial result');
	});

	it('finds an ipset member inbound', async () => {
		show('*', 'ipset:plain');
		runQuery('10.0.0.8', 'inbound');
		await vi.waitFor(() => {
			flushSync();
			expect(target.textContent).toContain('* → ipset:plain');
		});
	});

	it('says when the result is partial', async () => {
		show('group:synced@example.com', 'tag:db');
		runQuery('alice@example.com', 'outbound');
		await vi.waitFor(() => {
			flushSync();
			expect(target.textContent).toContain('Partial result.');
		});
		expect(target.textContent).toContain('No confirmed matches found.');
	});
});
