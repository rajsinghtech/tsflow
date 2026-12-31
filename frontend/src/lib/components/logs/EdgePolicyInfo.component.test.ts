import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { get } from 'svelte/store';
import { uiStore } from '#lib/stores/ui-store';
import { devices, filteredEdges, networkLogs, services } from '#lib/stores/network-store';
import { clearPolicyData, renderPolicy, tailnetUsers, type TailnetUser } from '#lib/stores/policy-store';
import { setActiveTailnet } from '#lib/services/tailnet-query';
import { grantPolicy } from '#lib/policy-engine/fixtures';
import type { TailnetPolicy } from '#lib/policy-engine/types';
import type { Device, NetworkLog } from '#lib/types';
import EdgePolicyInfo from './EdgePolicyInfo.svelte';

function device(id: string, addresses: string[], extra: Partial<Device> = {}): Device {
	return { id, name: id, hostname: id, addresses, os: 'linux', clientVersion: '', lastSeen: '', online: true, user: '', authorized: true, isExternal: false, ...extra };
}

function log(src: string, dst: string): NetworkLog {
	const ports = [{ proto: 6, port: 443, bytes: 10 }];
	return {
		logged: '',
		nodeId: src,
		start: '',
		end: '',
		virtualTraffic: [{ proto: 6, src, dst, txPkts: 1, txBytes: 10, ports, directional: { protocolBytes: { 6: 10 }, ports } }],
		subnetTraffic: [],
		physicalTraffic: []
	};
}

let target: HTMLDivElement;
let component: ReturnType<typeof mount> | null = null;

function show(policy: TailnetPolicy | null, src = 'nLaptop', dst = 'nDb') {
	if (policy) renderPolicy(JSON.stringify(policy));
	networkLogs.set([log(src, dst)]);
	uiStore.selectEdge(get(filteredEdges)[0].id);
	target = document.createElement('div');
	document.body.appendChild(target);
	component = mount(EdgePolicyInfo, { target });
	flushSync();
	return target.textContent ?? '';
}

const href = () => new URL(target.querySelector('a')!.getAttribute('href')!, 'http://localhost');

beforeEach(() => {
	clearPolicyData();
	devices.set([
		device('nLaptop', ['100.64.0.1', 'fd7a:115c:a1e0::1'], { user: 'alice@example.com' }),
		device('nDb', ['100.64.1.10'], { user: 'alice@example.com', tags: ['tag:db'] }),
		// The network store adds placeholder devices for bare addresses.
		device('10.0.0.8', [])
	]);
	services.set({ 'svc:wiki': { name: 'svc:wiki', addrs: ['100.100.0.5'] } });
	tailnetUsers.set([{ loginName: 'alice@example.com', role: 'member', type: 'member' } as TailnetUser]);
});

afterEach(async () => {
	if (component) await unmount(component);
	component = null;
	target?.remove();
	uiStore.clearSelection();
	setActiveTailnet(null);
	vi.unstubAllGlobals();
});

describe('EdgePolicyInfo', () => {
	it('names the grant that allowed a bare port to an ipset', () => {
		const text = show(grantPolicy('group:eng', 'ipset:plain', ['443']), 'nLaptop', '10.0.0.8');
		expect(text).toContain('group:eng → ipset:plain');
		expect(text).toContain('443');
		expect(text).toContain('grants[0]');
		expect(text).not.toContain('Partial result');
	});

	it('uses every address of a device and resolves services', () => {
		expect(show(grantPolicy('fd7a:115c:a1e0::1', 'svc:wiki'), 'nLaptop', '100.100.0.5')).toContain('svc:wiki');
	});

	it('treats the owner of a local device as a member without a user list', async () => {
		tailnetUsers.set([]);
		expect(show(grantPolicy('autogroup:member', 'tag:db'))).toContain('autogroup:member → tag:db');
		await unmount(component!);
		target.remove();
		devices.update((list) => list.map((d) => (d.id === 'nLaptop' ? { ...d, isExternal: true } : d)));
		expect(show(grantPolicy('autogroup:member', 'tag:db'))).toContain('No matching policy rules found');
	});

	it('links to the device side of unexplained subnet traffic', () => {
		show(grantPolicy('tag:web', 'tag:db'), '10.0.0.8', 'nLaptop');
		networkLogs.update(([entry]) => [{ ...entry, virtualTraffic: [], subnetTraffic: entry.virtualTraffic }]);
		uiStore.selectEdge(get(filteredEdges)[0].id);
		flushSync();
		expect(href().searchParams.get('query')).toBe('100.64.0.1');
	});

	it('says when the result is partial', () => {
		const text = show(grantPolicy('group:synced@example.com', 'tag:db'));
		expect(text).toContain('Partial result.');
		expect(text).toContain('group:synced@example.com');
		expect(text).not.toContain('No matching policy rules');
	});

	it('says when nothing matches', () => {
		expect(show(grantPolicy('autogroup:member', 'tag:web'))).toContain('No matching policy rules found');
	});

	it('links to the policy graph on the same tailnet with a real selector', () => {
		setActiveTailnet('lab');
		show(grantPolicy('*', '*'));
		expect(href().pathname).toBe('/policy');
		expect(href().searchParams.get('tailnet')).toBe('lab');
		expect(href().searchParams.get('query')).toBe('100.64.0.1');
		expect(href().searchParams.get('direction')).toBe('outbound');
	});

	it('loads the policy when a connection is selected', async () => {
		const body = JSON.stringify(grantPolicy('*', 'tag:db'));
		vi.stubGlobal('fetch', async (url: string) =>
			new Response(String(url).includes('/policy') ? body : JSON.stringify({ tailnets: [], users: [] }))
		);
		expect(show(null)).toBe('');
		await vi.waitFor(() => {
			flushSync();
			expect(target.textContent).toContain('* → tag:db');
		});
	});
});
