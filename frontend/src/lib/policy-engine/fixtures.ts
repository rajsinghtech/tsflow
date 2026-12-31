// Synthetic policy and tailnet used by the policy matching tests.
import type { Directory } from './selectors';
import type { TailnetPolicy } from './types';

export const ROLES = ['owner', 'admin', 'it-admin', 'network-admin', 'billing-admin', 'auditor'];

export const fixtureDirectory: Directory = {
	users: [
		{ loginName: 'alice@example.com', role: 'member', type: 'member' },
		{ loginName: 'bob@example.com', role: 'member', type: 'member' },
		{ loginName: 'carol@example.org', role: 'member', type: 'member' },
		{ loginName: 'guest@example.net', role: 'member', type: 'shared' },
		...ROLES.map((role) => ({ loginName: `${role}@example.com`, role, type: 'member' }))
	],
	devices: [
		{ id: 'nLaptop', name: 'laptop.example.ts.net', hostname: 'laptop', user: 'alice@example.com', addresses: ['100.64.0.1', 'fd7a:115c:a1e0::1'] },
		{ id: 'nDesktop', name: 'desktop.example.ts.net', hostname: 'desktop', user: 'alice@example.com', addresses: ['100.64.0.2'] },
		{ id: 'nPhone', name: 'phone.example.ts.net', hostname: 'phone', user: 'bob@example.com', addresses: ['100.64.0.3'] },
		{ id: 'nDb', name: 'db-1.example.ts.net', hostname: 'db-1', user: 'alice@example.com', tags: ['tag:db'], addresses: ['100.64.1.10'] },
		{ id: 'nWeb', name: 'web-1.example.ts.net', hostname: 'web-1', tags: ['tag:web'], addresses: ['100.64.1.11'] }
	],
	services: [{ name: 'svc:wiki', addrs: ['100.100.0.5'], tags: ['tag:wiki'] }]
};

export const fixtureDefinitions: TailnetPolicy = {
	groups: {
		'group:eng': ['alice@example.com', 'bob@example.com'],
		'group:solo': ['alice@example.com'],
		'group:empty': []
	},
	tagOwners: { 'tag:db': ['alice@example.com'], 'tag:web': ['group:eng'], 'tag:wiki': [] },
	hosts: { nas: '192.168.1.5', office: '192.168.1.0/24', 'db-host': '100.64.1.10' },
	ipsets: {
		'ipset:plain': ['10.0.0.0/24', '10.0.1.7'],
		'ipset:range': ['10.1.0.10-10.1.0.20', '2001:db8::5-2001:db8::9'],
		'ipset:host': ['host:nas'],
		'ipset:nested': ['ipset:plain', 'ipset:host'],
		'ipset:minus': ['add 10.2.0.0/16', 'remove 10.2.1.0/24'],
		'ipset:order': ['add 10.3.0.0/24', 'remove 10.3.0.0/25', 'add 10.3.0.9'],
		'ipset:minus-nested': ['add 192.168.1.0/24', 'remove ipset:host'],
		'ipset:net': ['add autogroup:internet', 'remove 203.0.113.0/24'],
		'ipset:tailnet': ['100.64.1.0/24'],
		'ipset:empty': [],
		'ipset:loop-a': ['ipset:loop-b'],
		'ipset:loop-b': ['ipset:loop-a'],
		'ipset:broken': ['add 10.0.0.0/8', 'remove host:missing'],
		'ipset:backwards': ['10.0.0.9-10.0.0.1']
	}
};

export function grantPolicy(src: string | string[], dst: string | string[], ip: string[] = ['*']): TailnetPolicy {
	return { ...fixtureDefinitions, grants: [{ src: [src].flat(), dst: [dst].flat(), ip }] };
}
