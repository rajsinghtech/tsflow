import { describe, expect, it } from 'vitest';
import { decodeInvestigation, deviceLink, encodeInvestigation, hasInvestigation, resolveLinkedNode, storedNodeId, type Investigation } from './investigation-url';

const decode = (s: string) => decodeInvestigation(new URLSearchParams(s));

describe('investigation links', () => {
	it('round-trips and keeps other params', () => {
		const state: Investigation = { search: 'port:443', nodeId: 'nWeb01CNTRL', edgeId: null, trafficTypes: ['virtual', 'exit'] };
		const params = encodeInvestigation(new URLSearchParams('tailnet=lab&from=now-1h&to=now'), state);
		expect(params.get('tailnet')).toBe('lab');
		expect(params.get('types')).toBe('virtual,exit');
		expect(decodeInvestigation(new URLSearchParams(params.toString()))).toEqual(state);
		const edge: Investigation = { search: '', nodeId: null, edgeId: 'a<->b|virtual', trafficTypes: [] };
		expect(decodeInvestigation(encodeInvestigation(params, edge))).toEqual(edge);
	});

	it('builds a device link that keeps tailnet and range', () => {
		expect(deviceLink('?tailnet=lab&from=now-1h&to=now', 'n1', 'web')).toBe('/?tailnet=lab&from=now-1h&to=now&q=web&device=n1');
		expect(deviceLink('', 'n1', 'web')).toBe('/?q=web&device=n1');
	});

	it('drops cleared values', () => {
		const params = encodeInvestigation(new URLSearchParams('q=web&device=a&types=exit&tailnet=lab'), {
			search: ' ',
			nodeId: null,
			edgeId: null,
			trafficTypes: null
		});
		expect(params.toString()).toBe('tailnet=lab');
		expect(hasInvestigation(params)).toBe(false);
	});

	it('ignores unknown traffic types', () => {
		expect(decode('types=bogus').trafficTypes).toBeNull();
		expect(decode('types=exit,bogus,virtual').trafficTypes).toEqual(['virtual', 'exit']);
	});

	it('resolves ids, addresses and unique hostnames', () => {
		const nodes = [
			{ id: 'n1', ips: ['100.64.0.1'], displayName: 'web', device: { id: 'n1', addresses: ['100.64.0.1', 'fd7a::1'] } },
			{ id: 'svc:api', ips: ['100.100.0.9'], displayName: 'api' },
			{ id: 'n2', displayName: 'twin' },
			{ id: 'n3', displayName: 'twin' }
		];
		expect(resolveLinkedNode(nodes, 'n1')).toBe('n1');
		expect(resolveLinkedNode(nodes, 'fd7a::1')).toBe('n1');
		expect(resolveLinkedNode(nodes, '100.100.0.9')).toBe('svc:api');
		expect(resolveLinkedNode(nodes, 'WEB')).toBe('n1');
		expect(resolveLinkedNode(nodes, 'twin')).toBeNull();
		expect(resolveLinkedNode(nodes, 'missing')).toBeNull();
	});

	it('resolves hostnames against every configured device', () => {
		const twin1 = { id: 'n1', hostname: 'twin', name: 'twin.example.ts.net', addresses: ['100.64.0.1'] };
		const twin2 = { id: 'n2', hostname: 'twin', name: 'twin-1.example.ts.net', addresses: ['100.64.0.2'] };
		const idle = { id: 'n3', hostname: 'idle', name: 'idle.example.ts.net', addresses: ['100.64.0.3'] };
		const placeholder = { id: '100.100.0.9', hostname: '100.100.0.9', name: '100.100.0.9', addresses: [] };
		const directory = {
			devices: [twin1, twin2, idle, placeholder],
			services: { 'svc:api': { name: 'svc:api', addrs: ['100.100.0.9'] } },
			records: { 'db.internal': { addrs: ['10.0.0.5'] } }
		};
		const active = [{ id: 'n1', displayName: 'twin', device: twin1 }];
		expect(resolveLinkedNode(active, 'twin', directory)).toBeNull();
		expect(resolveLinkedNode(active, 'idle', directory)).toBe('n3');
		expect(resolveLinkedNode([], 'api', directory)).toBe('svc:api');
		expect(resolveLinkedNode([], '100.100.0.9', directory)).toBe('svc:api');
		expect(resolveLinkedNode([], 'db.internal', directory)).toBe('record:db.internal');
		expect(storedNodeId('svc:api', directory)).toBe('100.100.0.9');
		expect(storedNodeId('record:db.internal', directory)).toBe('10.0.0.5');
		expect(storedNodeId('n1', directory)).toBe('n1');
	});
});
