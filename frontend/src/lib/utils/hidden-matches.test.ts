import { describe, expect, it } from 'vitest';
import type { NetworkLink, NetworkNode, TrafficType } from '#lib/types';
import { hiddenMatchTypes, trafficTypeList } from './hidden-matches';
import { focusesSearch, searchEscape } from './search-keys';
import { headerUsesNetwork } from './active-nodes';

const node = (id: string, user = '') => ({ id, displayName: id, ips: [], tags: [], user }) as unknown as NetworkNode;
const link = (source: string, target: string, trafficType: TrafficType, port = 443) =>
	({ source, target, trafficType, ports: new Set([port]) }) as unknown as NetworkLink;
const network = {
	nodes: [node('router', 'ada@example.com'), node('internet'), node('web')],
	links: [link('router', 'internet', 'exit'), link('router', 'web', 'physical', 41641), link('web', 'router', 'subnet', 22)]
};
const find = (search: string, trafficTypes: TrafficType[] = ['virtual', 'subnet']) =>
	hiddenMatchTypes(network, { search, trafficTypes, deviceScope: null });

describe('hidden matches', () => {
	it('names switched-off types that hold a match', () => {
		expect(find('internet')).toEqual(['exit']);
		expect(find('port:22', ['virtual'])).toEqual(['subnet']);
		expect(find('nothing')).toEqual([]);
	});

	it('offers physical only when it is the sole match', () => {
		expect(find('', [])).toEqual(['subnet', 'exit']);
		expect(find('port:41641')).toEqual(['physical']);
	});

	it('respects the device scope', () => {
		expect(hiddenMatchTypes(network, { search: '', trafficTypes: [], deviceScope: { owners: ['bob@example.com'], tags: [] } })).toEqual([]);
	});

	it('lists labels', () => {
		expect(trafficTypeList(['exit'])).toBe('Exit Node');
		expect(trafficTypeList(['virtual', 'subnet', 'exit'])).toBe('Virtual, Subnet and Exit Node');
	});
});

describe('search keys and header', () => {
	it('maps / and Escape', () => {
		const key = { key: '/', metaKey: false, ctrlKey: false, altKey: false };
		expect(focusesSearch(key)).toBe(true);
		expect(focusesSearch({ ...key, ctrlKey: true })).toBe(false);
		expect(searchEscape('web')).toBe('clear');
		expect(searchEscape('')).toBe('blur');
	});

	it('keeps counting from an emptied graph on Traffic', () => {
		expect(headerUsesNetwork('/', false, true, false)).toBe(true);
		expect(headerUsesNetwork('/', false, false, false)).toBe(false);
		expect(headerUsesNetwork('/analytics', true, true, true)).toBe(false);
		expect(headerUsesNetwork('/analytics', true, true, false)).toBe(true);
	});
});
