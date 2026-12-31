import { describe, expect, it } from 'vitest';
import { fixtureDefinitions, fixtureDirectory, grantPolicy } from './fixtures';
import { parsePolicyText } from './parser';
import { whatCanAccess, whatHasAccessTo } from './query';
import type { Directory } from './selectors';
import type { QueryResult, TailnetPolicy } from './types';

const graphOf = (policy: TailnetPolicy) => parsePolicyText(JSON.stringify(policy)).graph;

function outcome(result: QueryResult) {
	if (result.matches.length) return result.matches[0].partialCoverage ? 'some' : 'match';
	return result.unevaluated?.length ? 'partial' : 'none';
}

const outbound = (asked: string, src: string, directory: Directory = fixtureDirectory) =>
	outcome(whatCanAccess(graphOf(grantPolicy(src, 'tag:target')), asked, undefined, directory));
const inbound = (asked: string, dst: string, directory: Directory = fixtureDirectory) =>
	outcome(whatHasAccessTo(graphOf(grantPolicy('tag:origin', dst)), asked, undefined, directory));

describe('access query', () => {
	it.each([
		['tag:web', '*', 'match'],
		['alice@example.com', '*', 'match'],
		['group:eng', '*', 'match'],
		['10.0.0.1', '*', 'match'],
		['ipset:plain', '*', 'match'],
		['tag:never-mentioned', '*', 'match'],
		['new@example.com', '*', 'match'],
		['tag:web', 'autogroup:danger-all', 'match']
	])('%s is covered by %s', (asked, selector, want) => {
		expect(outbound(asked, selector)).toBe(want);
	});

	it.each([
		['10.0.0.8', 'ipset:plain', 'match'],
		['10.0.0.8', 'ipset:nested', 'match'],
		['10.0.0.8', '10.0.0.0/8', 'match'],
		['10.2.1.8', 'ipset:minus', 'none'],
		['192.168.1.5', 'nas', 'match'],
		['nas', 'ipset:host', 'match'],
		['host:nas', 'office', 'match'],
		['add 10.0.0.0/24', 'ipset:plain', 'match'],
		['10.1.0.12-10.1.0.14', 'ipset:range', 'match'],
		['198.51.100.1', 'autogroup:internet', 'match'],
		['10.0.0.8', 'tag:web', 'none'],
		['10.0.0.0/16', 'ipset:plain', 'some'],
		['ipset:nested', 'nas', 'some'],
		['10.0.0.8', 'ipset:broken', 'partial']
	])('inbound %s through %s is %s', (asked, selector, want) => {
		expect(inbound(asked, selector)).toBe(want);
	});

	it.each([
		['alice@example.com', 'group:eng', 'match'],
		['ALICE@example.com', 'alice@example.com', 'match'],
		['alice@example.com', 'autogroup:member', 'match'],
		['alice@example.com', 'user:*@example.com', 'match'],
		['alice@example.com', 'autogroup:admin', 'none'],
		['owner@example.com', 'autogroup:admin', 'match'],
		['autogroup:owner', 'autogroup:admin', 'match'],
		['admin@example.com', 'autogroup:owner', 'none'],
		['admin@example.com', 'autogroup:it-admin', 'none'],
		['it-admin@example.com', 'autogroup:it-admin', 'match'],
		['alice@example.com', 'tag:db', 'none'],
		['alice@example.com', '100.64.0.2', 'some'],
		['alice@example.com', 'group:synced@example.com', 'partial'],
		['tag:db', 'autogroup:tagged', 'match'],
		['tag:db', 'alice@example.com', 'none'],
		['tag:db', 'db-host', 'match'],
		['group:eng', 'autogroup:member', 'match'],
		['group:eng', 'user:*@example.com', 'match'],
		['group:eng', 'group:solo', 'none'],
		['group:solo', 'group:eng', 'match'],
		['group:synced@example.com', 'autogroup:member', 'match'],
		['group:synced@example.com', 'group:synced@example.com', 'match'],
		['autogroup:admin', 'autogroup:member', 'match'],
		['autogroup:tagged', 'tag:db', 'some'],
		['*', 'tag:db', 'none'],
		['100.64.0.1', 'group:eng', 'match'],
		['100.64.1.10', 'alice@example.com', 'none'],
		['laptop', 'group:eng', 'match'],
		['ipset:tailnet', 'tag:db', 'some']
	])('outbound %s through %s is %s', (asked, selector, want) => {
		expect(outbound(asked, selector)).toBe(want);
	});

	it('resolves autogroup:self through the rule source', () => {
		const graph = graphOf(grantPolicy('group:solo', 'autogroup:self'));
		expect(outcome(whatHasAccessTo(graph, 'alice@example.com', undefined, fixtureDirectory))).toBe('match');
		expect(outcome(whatHasAccessTo(graph, 'bob@example.com', undefined, fixtureDirectory))).toBe('none');
		expect(outcome(whatHasAccessTo(graph, 'group:solo', undefined, fixtureDirectory))).toBe('match');
		expect(outcome(whatHasAccessTo(graph, 'tag:db', undefined, fixtureDirectory))).toBe('none');
	});

	it('resolves services', () => {
		expect(inbound('svc:wiki', 'tag:wiki')).toBe('match');
		expect(inbound('100.100.0.5', 'svc:wiki')).toBe('match');
	});

	it('is partial without the user or device list', () => {
		expect(outbound('alice@example.com', 'autogroup:admin', {})).toBe('partial');
		expect(outbound('alice@example.com', 'ipset:plain', {})).toBe('partial');
		expect(outbound('100.64.0.1', 'tag:db', {})).toBe('partial');
		expect(outbound('100.64.9.9', 'tag:db')).toBe('partial');
		expect(outbound('10.0.0.1', 'tag:db', {})).toBe('none');
	});

	it('infers membership from devices without a user list', () => {
		const directory: Directory = {
			devices: [...fixtureDirectory.devices!, { id: 'nGuest', user: 'guest@example.net', addresses: ['100.64.5.5'], isExternal: true }]
		};
		expect(outbound('100.64.0.1', 'autogroup:member', directory)).toBe('match');
		expect(outbound('alice@example.com', 'user:*@example.com', directory)).toBe('match');
		expect(outbound('group:eng', 'autogroup:member', directory)).toBe('match');
		expect(outbound('carol@example.org', 'autogroup:member', {})).toBe('match');
		expect(outbound('guest@example.net', 'autogroup:member', directory)).toBe('none');
		expect(outbound('100.64.5.5', 'autogroup:member', directory)).toBe('none');
	});

	it('gives services no outbound access', () => {
		expect(outbound('svc:wiki', '*')).toBe('none');
		expect(outbound('svc:wiki', 'tag:wiki')).toBe('none');
		expect(outbound('svc:other', 'tag:wiki', {})).toBe('none');
		expect(outbound('100.100.0.5', '*')).toBe('none');
		expect(outbound('tag:wiki', '100.100.0.0/24')).toBe('none');
		expect(outbound('100.100.0.0/24', 'tag:wiki')).toBe('none');
		expect(inbound('svc:wiki', '*')).toBe('match');
	});

	it('covers every device that shares a name', () => {
		const directory: Directory = {
			devices: [
				{ id: 'n1', name: 'box.a.ts.net', hostname: 'box', tags: ['tag:db'], addresses: ['100.64.0.1'] },
				{ id: 'n2', name: 'box-1.a.ts.net', hostname: 'box', tags: ['tag:web'], addresses: ['100.64.0.2'] }
			]
		};
		expect(outbound('box', 'tag:db', directory)).toBe('some');
		expect(outbound('box', '*', directory)).toBe('match');
		expect(outbound('box.a.ts.net', 'tag:db', directory)).toBe('match');
	});

	it('is partial for a device name when the device list is missing', () => {
		expect(outbound('laptop', '*', {})).toBe('partial');
		expect(outbound('bogus:thing', '*', {})).toBe('none');
	});

	it('reports an unknown name', () => {
		const result = whatCanAccess(graphOf(grantPolicy('*', '*')), 'nonsense', undefined, fixtureDirectory);
		expect(result.matches).toEqual([]);
		expect(result.warnings[0].code).toBe('UNKNOWN_REFERENCE');
	});

	it('honors the edge kind filter and flags a default policy', () => {
		const graph = graphOf(grantPolicy('*', '*'));
		expect(whatCanAccess(graph, 'tag:db', { includeEdgeKinds: ['ssh'] }).matches).toEqual([]);
		expect(whatCanAccess(graphOf(fixtureDefinitions), 'tag:db').defaultAllowAll).toBe(true);
	});
});
