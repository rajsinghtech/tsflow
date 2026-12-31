import {
	INTERNET_SET,
	IpSetResolver,
	isTailnetAddress,
	parseIp,
	parsePrefix,
	setContains,
	setCovers,
	setsOverlap,
	type IpAddress,
	type IpSet
} from './ip-set';
import type { PolicyDefinitions, PolicyGraph } from './types';

/** A three-valued answer. "unknown" carries why it could not be decided. */
export type Verdict = 'yes' | 'no' | { unknown: string };
export type Side = 'src' | 'dst';

export const unknown = (reason: string): Verdict => ({ unknown: reason });
export const verdict = (value: boolean): Verdict => (value ? 'yes' : 'no');

export function allOf(...verdicts: Verdict[]): Verdict {
	if (verdicts.includes('no')) return 'no';
	return verdicts.find((v) => v !== 'yes') ?? 'yes';
}

export function anyOf(verdicts: Iterable<Verdict>): Verdict {
	let open: Verdict = 'no';
	for (const v of verdicts) {
		if (v === 'yes') return 'yes';
		if (v !== 'no' && open === 'no') open = v;
	}
	return open;
}

// Role autogroups select the users holding that role.
// https://tailscale.com/docs/reference/syntax/policy-file#autogroups
const ROLES = new Set(['owner', 'admin', 'it-admin', 'network-admin', 'billing-admin', 'auditor']);

// The tailnet Owner is also in autogroup:admin. The reference does not say so,
// but the admin console lists both for one user
// (https://github.com/tailscale/tailscale/issues/10263).
function roleCovers(autogroupRole: string, userRole: string): boolean {
	return autogroupRole === userRole || (autogroupRole === 'admin' && userRole === 'owner');
}

export function isRoleAutogroup(selector: string): boolean {
	return selector.startsWith('autogroup:') && ROLES.has(selector.slice('autogroup:'.length));
}

/** The autogroups a direct member with this role belongs to. */
export function autogroupsForRole(role: string | undefined): string[] {
	if (!role || !ROLES.has(role)) return ['autogroup:member'];
	return ['autogroup:member', ...[...ROLES].filter((r) => roleCovers(r, role)).map((r) => `autogroup:${r}`)];
}

export type Selector =
	| { kind: 'any' }
	| { kind: 'danger-all' }
	| { kind: 'user'; login: string }
	| { kind: 'group'; members: Set<string> }
	| { kind: 'unknown-group'; reason: string }
	| { kind: 'tag'; tag: string }
	| { kind: 'tagged' }
	| { kind: 'member'; domain?: string }
	| { kind: 'role'; role: string }
	| { kind: 'shared' }
	| { kind: 'self' }
	| { kind: 'internet' }
	| { kind: 'service'; name: string }
	| { kind: 'address'; set: IpSet }
	| { kind: 'external' }
	| { kind: 'unsupported'; reason: string };

export interface DirectoryUser {
	loginName: string;
	role?: string;
	type?: string;
}

export interface DirectoryDevice {
	id?: string;
	name?: string;
	hostname?: string;
	addresses?: string[];
	tags?: string[];
	user?: string;
	isExternal?: boolean;
}

export interface DirectoryService {
	name: string;
	addrs?: string[];
	tags?: string[];
}

/** Facts about the tailnet that the policy file refers to but does not hold. */
export interface Directory {
	/** Unset or empty when the users list is unavailable. */
	users?: DirectoryUser[];
	/** Unset when the device list is unavailable. */
	devices?: DirectoryDevice[];
	services?: DirectoryService[];
}

export interface Endpoint {
	/**
	 * device: a tailnet device with a known owner or tags.
	 * service: a Tailscale Service.
	 * host: an address outside the tailnet ranges, which has no identity.
	 * internet: the public side of exit traffic whose address was not recorded.
	 * unknown: possibly a tailnet device, with no known owner or tags.
	 */
	kind: 'device' | 'service' | 'host' | 'internet' | 'unknown';
	tags: string[];
	user?: string;
	addresses: IpAddress[];
	service?: string;
	/** Set on an observed device: whether it was shared in from another tailnet. */
	external?: boolean;
}

export interface EndpointInput {
	tags?: string[];
	user?: string;
	ips?: string[];
	service?: string;
	internet?: boolean;
	external?: boolean;
}

export function serviceSelector(name: string): string {
	return name.startsWith('svc:') ? name : `svc:${name}`;
}

export function policyTags(tags: string[] | undefined): string[] {
	return (tags ?? []).filter((tag) => tag.startsWith('tag:'));
}

export function makeEndpoint(input: EndpointInput): Endpoint {
	const addresses = (input.ips ?? []).map(parseIp).filter((a): a is IpAddress => a !== null);
	const tags = policyTags(input.tags);
	if (input.internet) return { kind: 'internet', tags: [], addresses: [] };
	if (input.service) return { kind: 'service', tags, addresses, service: input.service };
	// Tagging a device replaces its owner's identity. Any login still attached
	// is only the creator, and tag owners lend it none of their access.
	if (tags.length) return { kind: 'device', tags, addresses };
	if (input.user) {
		return { kind: 'device', tags: [], user: input.user.toLowerCase(), addresses, external: input.external ?? false };
	}
	const outside = addresses.length > 0 && !addresses.some(isTailnetAddress);
	return { kind: outside ? 'host' : 'unknown', tags: [], addresses };
}

const NO_IDENTITY = 'the owner and tags of a device are unknown';
const NO_ADDRESS = 'the address of an endpoint is unknown';

function isLogin(text: string): boolean {
	return /^[^@:\s*]+@[^@\s*]+$/.test(text);
}

function definitionsFromEdges(graph: PolicyGraph): PolicyDefinitions {
	const defs: PolicyDefinitions = { groups: {}, hosts: {}, ipsets: {}, defaultSrcPosture: [], defaultAllowAll: false };
	for (const node of graph.nodes) {
		if (node.type === 'group' && !node.id.includes('@')) defs.groups[node.id] ??= [];
		if (node.type === 'ipset') defs.ipsets[node.id] ??= [];
	}
	for (const edge of graph.edges) {
		if (edge.type === 'member-of' && edge.source.startsWith('group:')) (defs.groups[edge.source] ??= []).push(edge.target);
		if (edge.type === 'resolves-to') defs.hosts[edge.source] = edge.target;
		if (edge.type === 'contains') (defs.ipsets[edge.source] ??= []).push(edge.target);
	}
	return defs;
}

export class PolicyModel {
	readonly definitions: PolicyDefinitions;
	readonly directory: Directory;
	private readonly groups = new Map<string, Selector>();
	private readonly hosts: Map<string, string>;
	private readonly ipsets: IpSetResolver;
	private readonly users = new Map<string, DirectoryUser>();
	private readonly selectors = new Map<string, Selector>();
	/** Whether each login's devices are external. One local device makes it local. */
	private readonly externalOwners = new Map<string, boolean>();

	constructor(graph: PolicyGraph, directory: Directory = {}) {
		this.definitions = graph.definitions ?? definitionsFromEdges(graph);
		this.directory = directory;
		this.hosts = new Map(Object.entries(this.definitions.hosts));
		this.ipsets = new IpSetResolver(new Map(Object.entries(this.definitions.ipsets)), this.hosts);
		for (const [name, members] of Object.entries(this.definitions.groups)) {
			const odd = members.find((member) => !isLogin(member));
			this.groups.set(
				name,
				odd
					? { kind: 'unknown-group', reason: `group member "${odd}" is not a user` }
					: { kind: 'group', members: new Set(members.map((m) => m.toLowerCase())) }
			);
		}
		for (const user of directory.users ?? []) {
			if (user.loginName) this.users.set(user.loginName.toLowerCase(), user);
		}
		for (const device of directory.devices ?? []) {
			if (!device.user || policyTags(device.tags).length) continue;
			const login = device.user.toLowerCase();
			this.externalOwners.set(login, (this.externalOwners.get(login) ?? true) && !!device.isExternal);
		}
	}

	selector(raw: string): Selector {
		let parsed = this.selectors.get(raw);
		if (!parsed) {
			parsed = this.parse(raw);
			this.selectors.set(raw, parsed);
		}
		return parsed;
	}

	private parse(raw: string): Selector {
		if (raw === '*') return { kind: 'any' };
		if (/^[a-z]+:\/\//.test(raw)) return { kind: 'external' };
		if (raw.startsWith('tag:')) return { kind: 'tag', tag: raw };
		if (raw.startsWith('svc:')) return { kind: 'service', name: raw };
		if (raw.startsWith('group:')) {
			return (
				this.groups.get(raw) ?? {
					kind: 'unknown-group',
					reason: raw.includes('@')
						? 'membership is synced from an identity provider'
						: 'group is not defined in the policy'
				}
			);
		}
		if (raw.startsWith('ipset:')) {
			const compiled = this.ipsets.resolve(raw);
			return compiled.error !== undefined ? { kind: 'unsupported', reason: compiled.error } : { kind: 'address', set: compiled.set };
		}
		if (raw.startsWith('autogroup:')) return this.parseAutogroup(raw.slice('autogroup:'.length));
		if (raw.startsWith('user:')) {
			const domain = /^user:\*@([^@\s*]+)$/.exec(raw)?.[1];
			return domain ? { kind: 'member', domain: domain.toLowerCase() } : { kind: 'unsupported', reason: 'unsupported user pattern' };
		}
		const alias = raw.startsWith('host:') ? raw.slice(5) : raw;
		const host = this.hosts.get(alias);
		if (host !== undefined) {
			const range = parsePrefix(host);
			return range ? { kind: 'address', set: [range] } : { kind: 'unsupported', reason: `cannot read host address "${host}"` };
		}
		if (raw.startsWith('host:')) return { kind: 'unsupported', reason: 'host is not defined in the policy' };
		const range = parsePrefix(raw);
		if (range) return { kind: 'address', set: [range] };
		if (isLogin(raw)) return { kind: 'user', login: raw.toLowerCase() };
		return { kind: 'unsupported', reason: 'unsupported selector' };
	}

	private parseAutogroup(name: string): Selector {
		if (ROLES.has(name)) return { kind: 'role', role: name };
		switch (name) {
			case 'member':
			case 'members':
				return { kind: 'member' };
			case 'tagged':
				return { kind: 'tagged' };
			case 'shared':
				return { kind: 'shared' };
			case 'self':
				return { kind: 'self' };
			case 'internet':
				return { kind: 'internet' };
			case 'danger-all':
				return { kind: 'danger-all' };
			default:
				return { kind: 'unsupported', reason: 'unsupported autogroup' };
		}
	}

	/**
	 * Whether a login is a direct member of the tailnet. The users list needs
	 * the users:read scope. Without an answer from it, the owner of an untagged
	 * device that belongs to the tailnet is a member.
	 */
	membership(login: string, external = this.externalOwners.get(login)): Verdict {
		const user = this.users.get(login);
		if (user) return verdict(user.type !== 'shared');
		if (external !== undefined) return verdict(!external);
		// A login with no device of its own is taken to be a member too.
		if (this.users.size === 0) return 'yes';
		return unknown(`${login} is not in the tailnet user list`);
	}

	private shared(login: string, external = this.externalOwners.get(login)): Verdict {
		const user = this.users.get(login);
		if (user) return verdict(user.type === 'shared');
		if (external === false) return 'no';
		if (external) return unknown('not known whether the owner of a shared-in device accepted an invitation');
		return unknown(this.users.size === 0 ? 'the tailnet user list is unavailable' : `${login} is not in the tailnet user list`);
	}

	hasRole(login: string, role: string): Verdict {
		if (this.users.size === 0) return unknown('the tailnet user list is unavailable');
		const user = this.users.get(login);
		if (!user) return unknown(`the role of ${login} is unknown`);
		if (user.type === 'shared') return 'no';
		if (!user.role) return unknown(`the role of ${login} is unknown`);
		return verdict(roleCovers(role, user.role));
	}

	/** Whether a login satisfies a selector over users. */
	matchUser(selector: Selector, login: string, external?: boolean): Verdict {
		switch (selector.kind) {
			case 'user':
				return verdict(selector.login === login);
			case 'group':
				return verdict(selector.members.has(login));
			case 'unknown-group':
				return unknown(selector.reason);
			case 'member':
				if (selector.domain && login.slice(login.lastIndexOf('@') + 1) !== selector.domain) return 'no';
				return this.membership(login, external);
			case 'role':
				return this.hasRole(login, selector.role);
			case 'shared':
				return this.shared(login, external);
			default:
				return 'no';
		}
	}

	/** Whether a selector on one side of a rule covers an observed endpoint. */
	match(raw: string, side: Side, endpoint: Endpoint, peer: Endpoint): Verdict {
		const selector = this.selector(raw);
		switch (selector.kind) {
			case 'any':
				// As a source, "*" is traffic from tailnet devices and approved subnets.
				return verdict(side === 'dst' || (endpoint.kind !== 'internet' && endpoint.kind !== 'service'));
			case 'danger-all':
				return 'yes';
			case 'user':
			case 'group':
			case 'unknown-group':
			case 'member':
			case 'role':
			case 'shared':
				if (endpoint.user) return this.matchUser(selector, endpoint.user, endpoint.external);
				return endpoint.kind === 'unknown' ? unknown(NO_IDENTITY) : 'no';
			case 'tag':
				if (endpoint.kind === 'unknown') return unknown(NO_IDENTITY);
				return verdict(endpoint.tags.includes(selector.tag));
			case 'tagged':
				if (endpoint.kind === 'unknown') return unknown(NO_IDENTITY);
				if (endpoint.kind === 'service' && endpoint.tags.length) {
					return unknown('not known whether it covers tagged services');
				}
				return verdict(endpoint.tags.length > 0);
			case 'self': {
				const ownerless = (e: Endpoint) => !e.user && e.kind !== 'unknown';
				if (ownerless(endpoint) || ownerless(peer)) return 'no';
				if (!endpoint.user || !peer.user) return unknown(NO_IDENTITY);
				return verdict(endpoint.user === peer.user);
			}
			case 'internet':
				if (endpoint.kind === 'internet') return 'yes';
				if (endpoint.addresses.length === 0) {
					return endpoint.kind === 'unknown' ? unknown(NO_ADDRESS) : 'no';
				}
				return verdict(endpoint.addresses.some((a) => setContains(INTERNET_SET, a)));
			case 'service':
				if (endpoint.kind === 'unknown') return unknown('this endpoint may be a service');
				return verdict(endpoint.service === selector.name);
			case 'address':
				return matchAddress(selector.set, endpoint);
			case 'external':
				if (endpoint.kind === 'host' || endpoint.kind === 'internet' || endpoint.kind === 'service') return 'no';
				return unknown('refers to another tailnet');
			case 'unsupported':
				return unknown(selector.reason);
			default: {
				const unhandled: never = selector;
				return unhandled;
			}
		}
	}
}

function matchAddress(set: IpSet, endpoint: Endpoint): Verdict {
	if (endpoint.kind === 'internet') {
		if (setCovers(set, INTERNET_SET)) return 'yes';
		return setsOverlap(set, INTERNET_SET) ? unknown('the exit traffic destination was not recorded') : 'no';
	}
	if (endpoint.addresses.length === 0) return unknown(NO_ADDRESS);
	return verdict(endpoint.addresses.some((a) => setContains(set, a)));
}
