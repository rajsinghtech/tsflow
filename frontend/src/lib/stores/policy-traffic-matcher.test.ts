import { describe, expect, it } from 'vitest';
import { fixtureDefinitions, fixtureDirectory, grantPolicy, ROLES } from '#lib/policy-engine/fixtures';
import { parsePolicyText } from '#lib/policy-engine/parser';
import { makeEndpoint, PolicyModel, type Directory, type Endpoint } from '#lib/policy-engine/selectors';
import type { TailnetPolicy } from '#lib/policy-engine/types';
import type { NetworkLink, NetworkLinkDirection, TrafficType } from '#lib/types';
import { getProtocolName } from '#lib/utils/protocol';
import { processNetworkLogs } from '#lib/utils/network-processor';
import { evaluatePolicyForEdge, type PolicyEvaluation } from './policy-traffic-matcher';

const user = (login: string, ...ips: string[]) => makeEndpoint({ user: login, ips });
const tagged = (tag: string, ip: string, creator?: string) => makeEndpoint({ tags: [tag], user: creator, ips: [ip] });
const host = (ip: string) => makeEndpoint({ ips: [ip] });

const alice = user('alice@example.com', '100.64.0.1', 'fd7a:115c:a1e0::1');
const alice2 = user('alice@example.com', '100.64.0.2');
const bob = user('bob@example.com', '100.64.0.3');
const carol = user('carol@example.org', '100.64.0.4');
const guest = user('guest@example.net', '100.64.0.5');
const stranger = user('stranger@example.com', '100.64.0.6');
const outsider = makeEndpoint({ user: 'visitor@example.net', ips: ['100.64.0.7'], external: true });
const db = tagged('tag:db', '100.64.1.10', 'alice@example.com');
const web = tagged('tag:web', '100.64.1.11');
const wiki = makeEndpoint({ service: 'svc:wiki', tags: ['tag:wiki'], ips: ['100.100.0.5'] });
const mystery = host('100.64.9.9');
const internet = makeEndpoint({ internet: true });

const TCP = 6;
const UDP = 17;
const ICMP = 1;
const ICMPV6 = 58;

function observed(proto: number, ports: number[], reverse = false): NetworkLinkDirection {
	const protocol = getProtocolName(proto);
	return {
		source: reverse ? 'b' : 'a',
		target: reverse ? 'a' : 'b',
		protocol,
		ports: new Set(ports),
		...(protocol === 'other' && proto ? { protoNumber: proto } : {})
	};
}

interface Flow {
	proto?: number;
	ports?: number[];
	type?: TrafficType;
	reverse?: boolean;
	both?: boolean;
	directory?: Directory;
}

function evaluate(policy: TailnetPolicy | string, src: Endpoint, dst: Endpoint, flow: Flow = {}): PolicyEvaluation {
	const parsed = parsePolicyText(typeof policy === 'string' ? policy : JSON.stringify(policy));
	expect(parsed.errors).toEqual([]);
	const direction = observed(flow.proto ?? TCP, flow.ports ?? [443], flow.reverse);
	const link: NetworkLink = {
		id: 'a<->b',
		source: 'a',
		target: 'b',
		originalSource: 'a',
		originalTarget: 'b',
		totalBytes: 1,
		txBytes: 1,
		rxBytes: 0,
		packets: 1,
		protocol: direction.protocol,
		trafficType: flow.type ?? 'virtual',
		ports: direction.ports,
		directions: flow.both ? [direction, observed(flow.proto ?? TCP, flow.ports ?? [443], !flow.reverse)] : [direction]
	};
	const model = new PolicyModel(parsed.graph, flow.directory ?? fixtureDirectory);
	return evaluatePolicyForEdge(link, parsed.graph, model, src, dst);
}

type Outcome = 'match' | 'none' | 'partial';

function outcome(result: PolicyEvaluation): Outcome {
	if (result.matches.length) return 'match';
	return result.unevaluated.length ? 'partial' : 'none';
}

describe('grant ip entries', () => {
	const cases: [string, number, number[], Outcome][] = [
		['*', TCP, [1], 'match'],
		['*', UDP, [65535], 'match'],
		['*', ICMP, [], 'match'],
		['*', 47, [], 'none'],
		['*', 132, [9], 'none'],
		['443', TCP, [443], 'match'],
		['443', UDP, [443], 'match'],
		['443', ICMP, [], 'match'],
		['443', TCP, [444], 'none'],
		['443', 132, [443], 'none'],
		['8000-8100', TCP, [8000], 'match'],
		['8000-8100', UDP, [8100], 'match'],
		['8000-8100', TCP, [8101], 'none'],
		['tcp:443', TCP, [443], 'match'],
		['tcp:443', UDP, [443], 'none'],
		['udp:50-60', UDP, [53], 'match'],
		['tcp:*', TCP, [9], 'match'],
		['*:443', TCP, [443], 'match'],
		['6:443', TCP, [443], 'match'],
		['17:*', UDP, [53], 'match'],
		['icmp:*', ICMP, [], 'match'],
		['icmp:*', TCP, [443], 'none'],
		['ipv6-icmp:*', ICMPV6, [], 'match'],
		['tcp:443', ICMPV6, [], 'match'],
		['gre:*', 47, [], 'match'],
		['ip-in-ip:*', 4, [], 'match'],
		['ipv4:*', 4, [], 'match'],
		['esp:*', 50, [], 'match'],
		['sctp:9000', 132, [9000], 'match'],
		['gre:*', 50, [], 'none'],
		['443', TCP, [], 'partial'],
		['*', TCP, [], 'match'],
		['tcp', TCP, [443], 'partial'],
		['70000', TCP, [443], 'partial'],
		['bogus:443', TCP, [443], 'partial']
	];
	it.each(cases)('%s against protocol %i ports %j is %s', (spec, proto, ports, want) => {
		expect(outcome(evaluate(grantPolicy('*', 'tag:db', [spec]), alice, db, { proto, ports }))).toBe(want);
	});

	it('matches any entry of the list', () => {
		expect(outcome(evaluate(grantPolicy('*', '*', ['22', 'tcp:443']), alice, db))).toBe('match');
	});

	it('keeps the protocol number of uncommon protocols', () => {
		const { links } = processNetworkLogs(
			[
				{
					logged: '',
					nodeId: 'a',
					start: '',
					end: '',
					virtualTraffic: [{ proto: 58, src: 'a', dst: 'b', txPkts: 1, txBytes: 1, directional: { protocolBytes: { 58: 1 } } }],
					subnetTraffic: [],
					physicalTraffic: []
				}
			],
			[]
		);
		expect(links[0].directions?.[0]).toMatchObject({ protocol: 'other', protoNumber: 58 });
	});
});

describe('acl rules', () => {
	const acl = (dst: string, extra: object = {}): TailnetPolicy => ({
		...fixtureDefinitions,
		acls: [{ action: 'accept', src: ['*'], dst: [dst], ...extra }]
	});
	it.each<[TailnetPolicy, Endpoint, number, number[], Outcome]>([
		[acl('tag:db:80,443'), db, TCP, [443], 'match'],
		[acl('tag:db:80,443'), db, UDP, [80], 'match'],
		[acl('tag:db:80,443'), db, TCP, [81], 'none'],
		[acl('tag:db:*'), db, 47, [], 'none'],
		[acl('tag:db:22', { proto: 'tcp' }), db, ICMP, [], 'match'],
		[acl('tag:db:443', { proto: '6' }), db, TCP, [443], 'match'],
		[acl('tag:db:443', { proto: 6 }), db, TCP, [443], 'match'],
		[acl('tag:db:*', { proto: 'udp' }), db, TCP, [443], 'none'],
		[acl('192.168.1.0/24:443'), host('192.168.1.9'), TCP, [443], 'match'],
		[acl('nas:443'), host('192.168.1.5'), TCP, [443], 'match'],
		[acl('ipset:plain:*'), host('10.0.0.9'), TCP, [443], 'match'],
		[acl('[fd7a:115c:a1e0::1]:80,443'), alice, TCP, [443], 'match'],
		[{ acls: [{ action: 'accept', users: ['*'], ports: ['tag:db:443'] } as never] }, db, TCP, [443], 'match']
	])('%#', (policy, dst, proto, ports, want) => {
		expect(outcome(evaluate(policy, bob, dst, { proto, ports }))).toBe(want);
	});

	it('reads keys regardless of case', () => {
		const text = '{"ACLs": [{"Action": "accept", "Users": ["*"], "Ports": ["tag:db:22"]}]}';
		expect(outcome(evaluate(text, alice, db))).toBe('none');
		expect(outcome(evaluate(text, alice, db, { ports: [22] }))).toBe('match');
	});
});

describe('address selectors', () => {
	it.each<[string, string, Outcome]>([
		['10.9.9.9', '10.9.9.9', 'match'],
		['10.9.9.9', '10.9.9.8', 'none'],
		['10.9.0.0/16', '10.9.200.1', 'match'],
		['10.9.0.0/16', '10.10.0.1', 'none'],
		['2001:db8::/32', '2001:db8:1::1', 'match'],
		['2001:db8::/32', '10.0.0.1', 'none'],
		['nas', '192.168.1.5', 'match'],
		['host:nas', '192.168.1.5', 'match'],
		['office', '192.168.1.77', 'match'],
		['office', '192.168.2.1', 'none'],
		['ipset:plain', '10.0.0.200', 'match'],
		['ipset:plain', '10.0.1.7', 'match'],
		['ipset:plain', '10.0.1.8', 'none'],
		['ipset:range', '10.1.0.10', 'match'],
		['ipset:range', '10.1.0.20', 'match'],
		['ipset:range', '10.1.0.21', 'none'],
		['ipset:range', '2001:db8::7', 'match'],
		['ipset:host', '192.168.1.5', 'match'],
		['ipset:nested', '192.168.1.5', 'match'],
		['ipset:minus', '10.2.0.1', 'match'],
		['ipset:minus', '10.2.1.1', 'none'],
		['ipset:order', '10.3.0.9', 'match'],
		['ipset:order', '10.3.0.10', 'none'],
		['ipset:minus-nested', '192.168.1.5', 'none'],
		['ipset:minus-nested', '192.168.1.6', 'match'],
		['ipset:net', '198.51.100.1', 'match'],
		['ipset:net', '203.0.113.1', 'none'],
		['ipset:net', '10.0.0.1', 'none'],
		['ipset:empty', '10.0.0.1', 'none'],
		['ipset:loop-a', '10.0.0.1', 'partial'],
		['ipset:broken', '10.0.0.1', 'partial'],
		['ipset:backwards', '10.0.0.1', 'partial'],
		['ipset:missing', '10.0.0.1', 'partial'],
		['host:missing', '10.0.0.1', 'partial']
	])('%s for %s is %s', (selector, ip, want) => {
		expect(outcome(evaluate(grantPolicy('*', selector), alice, host(ip), { type: 'subnet' }))).toBe(want);
		expect(outcome(evaluate(grantPolicy(selector, 'tag:db'), host(ip), db, { type: 'subnet' }))).toBe(want);
	});

	it('matches any address of a device', () => {
		expect(outcome(evaluate(grantPolicy('*', 'fd7a:115c:a1e0::/48'), bob, alice))).toBe('match');
		expect(outcome(evaluate(grantPolicy('*', 'db-host'), bob, db))).toBe('match');
	});

	it('is partial when the endpoint has no address', () => {
		expect(outcome(evaluate(grantPolicy('*', '10.0.0.0/8'), alice, makeEndpoint({ tags: ['tag:db'] })))).toBe('partial');
	});
});

describe('identity selectors', () => {
	it.each<[string, Endpoint, Outcome]>([
		['*', alice, 'match'],
		['*', host('10.0.0.1'), 'match'],
		['autogroup:danger-all', alice, 'match'],
		['alice@example.com', alice, 'match'],
		['Alice@Example.com', alice, 'match'],
		['alice@example.com', bob, 'none'],
		['group:eng', bob, 'match'],
		['group:eng', carol, 'none'],
		['group:empty', alice, 'none'],
		['group:synced@example.com', alice, 'partial'],
		['group:synced@example.com', web, 'none'],
		['group:undefined', alice, 'partial'],
		['tag:web', web, 'match'],
		['tag:web', alice, 'none'],
		['autogroup:tagged', web, 'match'],
		['autogroup:tagged', alice, 'none'],
		['autogroup:member', alice, 'match'],
		['autogroup:members', alice, 'match'],
		['autogroup:member', guest, 'none'],
		['autogroup:member', stranger, 'match'],
		['autogroup:member', outsider, 'none'],
		['autogroup:shared', outsider, 'partial'],
		['autogroup:shared', guest, 'match'],
		['autogroup:shared', alice, 'none'],
		['user:*@example.org', carol, 'match'],
		['user:*@example.org', alice, 'none'],
		['user:*@example.net', guest, 'none'],
		['user:a*@example.com', alice, 'partial'],
		['autogroup:future', alice, 'partial'],
		['group://partner/eng', alice, 'partial'],
		['tag://partner/ci', web, 'partial'],
		['mystery-name', alice, 'partial'],
		['tag:web', mystery, 'partial'],
		['alice@example.com', mystery, 'partial'],
		['tag:web', host('10.0.0.1'), 'none'],
		['tag:web', host('fd7a:115c:a1e0:b1a::a00:1'), 'none'],
		['autogroup:member', host('10.0.0.1'), 'none']
	])('source %s is checked (%#)', (selector, src, want) => {
		expect(outcome(evaluate(grantPolicy(selector, 'tag:db'), src, db))).toBe(want);
	});

	it.each(ROLES)('autogroup:%s covers that role, and admin also covers the owner', (role) => {
		for (const other of ROLES) {
			const src = user(`${other}@example.com`, '100.64.2.1');
			const covered = other === role || (role === 'admin' && other === 'owner');
			expect(outcome(evaluate(grantPolicy(`autogroup:${role}`, 'tag:db'), src, db))).toBe(covered ? 'match' : 'none');
		}
	});

	it.each<[string, Endpoint, Outcome]>([
		['autogroup:member', alice, 'match'],
		['autogroup:members', alice, 'match'],
		['user:*@example.com', alice, 'match'],
		['autogroup:member', outsider, 'none'],
		['user:*@example.net', outsider, 'none'],
		['autogroup:member', db, 'none'],
		['autogroup:shared', alice, 'none'],
		['autogroup:shared', outsider, 'partial'],
		['autogroup:admin', alice, 'partial']
	])('without a user list, %s falls back to the device (%#)', (selector, src, want) => {
		expect(outcome(evaluate(grantPolicy(selector, 'tag:web'), src, web, { directory: {} }))).toBe(want);
	});

	it.each(['alice@example.com', 'group:eng', 'autogroup:member', 'user:*@example.com'])(
		'a tagged device gets nothing from %s through its creator or tag owner',
		(selector) => {
			expect(outcome(evaluate(grantPolicy(selector, 'tag:web'), db, web))).toBe('none');
			expect(outcome(evaluate(grantPolicy('tag:web', selector), web, db))).toBe('none');
		}
	);

	it('gives a tagged device with a creator login autogroup:tagged', () => {
		expect(outcome(evaluate(grantPolicy('autogroup:tagged', 'tag:web'), db, web))).toBe('match');
	});

	it.each<[Endpoint, Endpoint, Outcome]>([
		[alice, alice2, 'match'],
		[alice, bob, 'none'],
		[alice, db, 'none'],
		[alice, host('10.0.0.1'), 'none'],
		[alice, mystery, 'partial']
	])('autogroup:self (%#)', (src, dst, want) => {
		expect(outcome(evaluate(grantPolicy('autogroup:member', 'autogroup:self'), src, dst))).toBe(want);
	});

	it.each<[string, Endpoint, Outcome]>([
		['svc:wiki', wiki, 'match'],
		['svc:other', wiki, 'none'],
		['svc:wiki', db, 'none'],
		['svc:wiki', mystery, 'partial'],
		['tag:wiki', wiki, 'match'],
		['*', wiki, 'match'],
		['100.100.0.0/24', wiki, 'match'],
		['autogroup:member', wiki, 'none']
	])('destination %s for services (%#)', (selector, dst, want) => {
		expect(outcome(evaluate(grantPolicy('*', selector), alice, dst))).toBe(want);
	});
});

describe('internet and exit traffic', () => {
	it.each<[string, Outcome]>([
		['198.51.100.1', 'match'],
		['2001:db8::1', 'match'],
		['10.0.0.1', 'none'],
		['172.16.0.1', 'none'],
		['192.168.0.1', 'none'],
		['169.254.0.1', 'none'],
		['100.64.0.9', 'none'],
		['fd00::1', 'none']
	])('autogroup:internet for %s is %s', (ip, want) => {
		expect(outcome(evaluate(grantPolicy('*', 'autogroup:internet'), alice, host(ip)))).toBe(want);
	});

	const exit: Flow = { type: 'exit', proto: 0, ports: [] };
	it.each<[string, string[], Outcome]>([
		['autogroup:internet', ['*'], 'match'],
		['*', ['*'], 'match'],
		['autogroup:internet', ['443'], 'partial'],
		['0.0.0.0/0', ['*'], 'partial'],
		['ipset:net', ['*'], 'partial'],
		['10.0.0.0/8', ['*'], 'none'],
		['tag:db', ['*'], 'none']
	])('exit traffic to %s on %j is %s', (dst, ip, want) => {
		expect(outcome(evaluate(grantPolicy('alice@example.com', dst, ip), alice, internet, exit))).toBe(want);
		expect(outcome(evaluate(grantPolicy('alice@example.com', dst, ip), internet, alice, exit))).toBe(want);
	});
});

describe('evaluation', () => {
	it('matches a bare port grant to an ipset and names the rule', () => {
		const policy = { ...fixtureDefinitions, grants: [
			{ src: ['tag:web'], dst: ['tag:db'], ip: ['22'] },
			{ src: ['group:eng'], dst: ['ipset:plain'], ip: ['443'] }
		] };
		const result = evaluate(policy, alice, host('10.0.0.8'));
		expect(result.matches).toMatchObject([{ source: 'group:eng', target: 'ipset:plain', ruleIndex: 1, initiator: 'a' }]);
		expect(result.unevaluated).toEqual([]);
	});

	it('records which side opened a reverse match', () => {
		expect(evaluate(grantPolicy('tag:db', 'tag:web'), web, db, { reverse: true }).matches[0].initiator).toBe('b');
	});

	it('reports only selectors that could change the result', () => {
		expect(evaluate(grantPolicy('group:x@example.com', 'tag:web'), alice, db).unevaluated).toEqual([]);
		expect(evaluate(grantPolicy('group:x@example.com', 'tag:db', ['22']), alice, db).unevaluated).toEqual([]);
		expect(evaluate(grantPolicy(['group:x@example.com', 'group:eng'], 'tag:db'), alice, db).unevaluated).toEqual([]);
		expect(evaluate(grantPolicy('group:x@example.com', ['tag:db', '*']), alice, db).unevaluated).toEqual([
			{ selector: 'group:x@example.com', reason: 'membership is synced from an identity provider' }
		]);
	});

	it('shows app-only grants beside a network grant only', () => {
		const app = { src: ['*'], dst: ['tag:db'], app: { 'example.com/cap/x': [{}] } };
		expect(evaluate({ grants: [app] }, alice, db).matches).toEqual([]);
		const both = evaluate({ grants: [app, { src: ['*'], dst: ['tag:db'], ip: ['443'] }] }, alice, db);
		expect(both.matches.map((m) => [m.ruleIndex, !!m.appOnly])).toEqual([[1, false], [0, true]]);
	});

	it('lists posture and via conditions', () => {
		const policy: TailnetPolicy = {
			defaultSrcPosture: ['posture:base'],
			grants: [
				{ src: ['*'], dst: ['*'], ip: ['*'] },
				{ src: ['*'], dst: ['*'], ip: ['*'], srcPosture: ['posture:strict'], via: ['tag:router'] }
			]
		};
		expect(evaluate(policy, alice, host('10.0.0.1')).matches.map((m) => m.conditions)).toEqual([
			['requires posture:base'],
			['requires posture:strict', 'via tag:router']
		]);
		expect(evaluate(policy, host('10.0.0.1'), db).matches[0].conditions).toEqual([]);
	});

	it('applies the default allow-all rule only without acls and grants', () => {
		expect(evaluate({}, alice, db).matches).toMatchObject([{ isDefault: true }]);
		expect(evaluate({ grants: [] }, alice, db).matches).toEqual([]);
		expect(evaluate({ acls: [] }, alice, db).matches).toEqual([]);
	});

	it('matches ssh rules on tcp 22', () => {
		const policy: TailnetPolicy = { grants: [], ssh: [{ action: 'accept', src: ['autogroup:member'], dst: ['autogroup:self'], users: ['root'] }] };
		expect(outcome(evaluate(policy, alice, alice2, { ports: [22] }))).toBe('match');
		expect(outcome(evaluate(policy, alice, alice2, { proto: ICMP, ports: [] }))).toBe('none');
	});

	it('does not evaluate physical or internal control traffic', () => {
		expect(evaluate(grantPolicy('*', '*'), alice, db, { type: 'physical' }).notApplicable).toBeTruthy();
		expect(evaluate(grantPolicy('*', '*'), alice, db, { proto: 99, ports: [] }).notApplicable).toBeTruthy();
	});
});

describe('reply traffic', () => {
	const grants = (...list: [string, string, string][]): TailnetPolicy => ({
		...fixtureDefinitions,
		grants: list.map(([src, dst, ip]) => ({ src: [src], dst: [dst], ip: [ip] }))
	});
	const subnet = host('10.0.0.5');

	it.each([false, true])('takes the device as the opener of subnet traffic (reverse first: %s)', (reverse) => {
		const policy = grants(['*', '*', '*'], ['group:eng', 'ipset:plain', '443']);
		const result = evaluate(policy, subnet, alice, { type: 'subnet', both: true, reverse });
		expect(result.matches.map((m) => m.initiator)).toEqual(['b', 'b']);
	});

	it('reads a lone reply from a subnet host as traffic the device opened', () => {
		const result = evaluate(grants(['group:eng', 'ipset:plain', '443']), subnet, alice, { type: 'subnet' });
		expect(result.matches[0].initiator).toBe('b');
	});

	it('still finds a rule that only lets the subnet host open the connection', () => {
		const result = evaluate(grants(['ipset:plain', 'group:eng', '443']), subnet, alice, { type: 'subnet', both: true });
		expect(result.matches.map((m) => m.initiator)).toEqual(['a']);
	});

	it('never takes a service as the opener', () => {
		expect(evaluate(grants(['*', '*', '*']), wiki, alice).matches[0].initiator).toBe('b');
		expect(outcome(evaluate(grants(['tag:wiki', '*', '*']), wiki, alice, { both: true }))).toBe('none');
	});

	it.each([false, true])('ignores undecided rules for the reply side (reverse first: %s)', (reverse) => {
		const policy = grants(['group:eng', 'tag:db', '443'], ['tag:db', 'group:x@example.com', '*']);
		const result = evaluate(policy, alice, db, { both: true, reverse });
		expect(result.matches.map((m) => m.initiator)).toEqual(['a']);
		expect(result.unevaluated).toEqual([]);
	});

	it('keeps undecided rules on the opening side and when neither side is explained', () => {
		const opening = grants(['group:eng', 'tag:db', '443'], ['group:x@example.com', 'tag:db', '*']);
		expect(evaluate(opening, alice, db, { both: true }).unevaluated).toHaveLength(1);
		const neither = grants(['tag:db', 'group:x@example.com', '*']);
		expect(outcome(evaluate(neither, alice, db, { both: true }))).toBe('partial');
	});

	it('prefers the more specific rule, then the person, as the opener', () => {
		const specific = grants(['*', '*', '*'], ['tag:web', 'tag:db', '443']);
		expect(evaluate(specific, db, web, { both: true }).matches.every((m) => m.initiator === 'b')).toBe(true);
		expect(evaluate(grants(['*', '*', '*']), db, alice, { both: true }).matches[0].initiator).toBe('b');
	});
});
