import { describe, expect, it } from 'vitest';
import { cidrContains, parseCidr, parsePortQuery, portMatches } from './search-query';
import { indexAgreesWithSearch } from './node-search-index';
import { nodeMatchesSearch } from './node-search';

const inside = (cidr: string, ip: string) => cidrContains(parseCidr(cidr)!, ip);

describe('CIDR search', () => {
	it('matches IPv4 ranges on any boundary', () => {
		expect(inside('10.20.0.0/24', '10.20.0.255')).toBe(true);
		expect(inside('10.20.0.0/24', '10.20.1.0')).toBe(false);
		expect(inside('100.64.0.0/10', '100.127.255.1')).toBe(true);
		expect(inside('100.64.0.0/10', '100.128.0.1')).toBe(false);
		expect(inside('0.0.0.0/0', '8.8.8.8')).toBe(true);
		expect(inside('10.0.0.1/32', '10.0.0.2')).toBe(false);
	});

	it('matches IPv6 ranges and never crosses families', () => {
		expect(inside('fd7a:115c:a1e0::/48', 'fd7a:115c:a1e0::1234')).toBe(true);
		expect(inside('fd7a:115c:a1e0::/48', 'fd7a:115c:a1e1::1')).toBe(false);
		expect(inside('2001:db8::/32', '2001:0db8:0:0:0:0:0:1')).toBe(true);
		expect(inside('::ffff:10.0.0.0/104', '::ffff:a00:1')).toBe(true);
		expect(inside('::/0', '10.0.0.1')).toBe(false);
		expect(inside('10.0.0.0/8', 'svc:web')).toBe(false);
	});

	it('rejects text that is not a CIDR', () => {
		for (const text of ['10.0.0.0', '10.0.0.0/33', '10.0.0/8', 'web/24', '::1/129', '1::2::3/64', '10.0.0.0/']) {
			expect(parseCidr(text)).toBeNull();
		}
	});
});

describe('port search', () => {
	const hit = (q: string, ...ports: number[]) => portMatches(parsePortQuery(q)!, ports);

	it('reads one port, a list and a range', () => {
		expect(hit('port:443', 22, 443)).toBe(true);
		expect(hit('PORT: 80,443', 80)).toBe(true);
		expect(hit('port:8000-8100', 8080)).toBe(true);
		expect(hit('port:8000-8100', 8101)).toBe(false);
	});

	it('matches nothing for an invalid port and ignores other queries', () => {
		for (const q of ['port:', 'port:0', 'port:70000', 'port:ssh', 'port:90-80', 'port:1-2-3']) {
			expect(parsePortQuery(q)).toEqual({ ranges: [] });
			expect(hit(q, 80)).toBe(false);
		}
		expect(parsePortQuery('443')).toBeNull();
	});
});

describe('node matching', () => {
	const nodes = [
		{ id: 'a', displayName: 'web', ips: ['100.64.0.1'], incomingPorts: new Set([443]), device: { addresses: ['100.64.0.1', 'fd7a:115c:a1e0::1'] } },
		{ id: 'b', displayName: '10.20.0.5', ips: ['10.20.0.5'], incomingPorts: new Set([22]) },
		{ id: 'c', displayName: 'internet', ips: [] }
	];

	it('finds nodes by CIDR, including a device address not seen in flows', () => {
		expect(nodeMatchesSearch(nodes[1], '10.20.0.0/16')).toBe(true);
		expect(nodeMatchesSearch(nodes[1], 'ip:10.20.0.0/16')).toBe(true);
		expect(nodeMatchesSearch(nodes[0], 'fd7a:115c:a1e0::/48')).toBe(true);
		expect(nodeMatchesSearch(nodes[2], '0.0.0.0/0')).toBe(false);
	});

	it('agrees with the index', () => {
		for (const q of ['10.20.0.0/16', 'ip:100.64.0.0/10', 'fd7a::/8', 'port:443', 'port:x', 'ip:10.2']) {
			expect(indexAgreesWithSearch(nodes, q)).toBe(true);
		}
	});
});
