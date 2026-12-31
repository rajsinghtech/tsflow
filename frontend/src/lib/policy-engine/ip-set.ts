// Address arithmetic for policy selectors: IPs, CIDRs, ranges and ipsets.

export interface IpAddress {
	v6: boolean;
	value: bigint;
}

/** An inclusive range of addresses in one family. */
export interface IpRange {
	v6: boolean;
	lo: bigint;
	hi: bigint;
}

/** Disjoint ranges, sorted with every IPv4 range before every IPv6 range. */
export type IpSet = readonly IpRange[];

const ZERO = BigInt(0);
const ONE = BigInt(1);

function parseV4(text: string): bigint | null {
	const parts = text.split('.');
	if (parts.length !== 4) return null;
	let value = 0;
	for (const part of parts) {
		if (!/^\d{1,3}$/.test(part) || Number(part) > 255) return null;
		value = value * 256 + Number(part);
	}
	return BigInt(value);
}

function parseV6(text: string): bigint | null {
	let body = text;
	const tail: number[] = [];
	if (body.includes('.')) {
		const cut = body.lastIndexOf(':');
		const v4 = parseV4(body.slice(cut + 1));
		if (v4 === null) return null;
		const n = Number(v4);
		tail.push(Math.floor(n / 65536), n % 65536);
		body = body.slice(0, cut + 1);
		if (!body.endsWith('::')) body = body.slice(0, -1);
	}
	const halves = body.split('::');
	if (halves.length > 2) return null;
	const groups = (half: string) => (half === '' ? [] : half.split(':'));
	const left = groups(halves[0]);
	const right = halves.length === 2 ? groups(halves[1]) : [];
	if (![...left, ...right].every((group) => /^[0-9a-fA-F]{1,4}$/.test(group))) return null;
	const count = left.length + right.length + tail.length;
	if (halves.length === 2 ? count > 7 : count !== 8) return null;
	const all = [
		...left.map((g) => parseInt(g, 16)),
		...new Array<number>(8 - count).fill(0),
		...right.map((g) => parseInt(g, 16)),
		...tail
	];
	return all.reduce((acc, g) => (acc << BigInt(16)) | BigInt(g), ZERO);
}

export function parseIp(text: string): IpAddress | null {
	const raw = text.trim();
	if (raw.includes(':')) {
		const value = parseV6(raw.replace(/^\[(.*)\]$/, '$1'));
		return value === null ? null : { v6: true, value };
	}
	const value = parseV4(raw);
	return value === null ? null : { v6: false, value };
}

export function addressRange(address: IpAddress): IpRange {
	return { v6: address.v6, lo: address.value, hi: address.value };
}

/** Parses an IP address or a CIDR prefix. */
export function parsePrefix(text: string): IpRange | null {
	const [ipText, bitsText, extra] = text.trim().split('/');
	if (extra !== undefined) return null;
	const address = parseIp(ipText);
	if (!address) return null;
	if (bitsText === undefined) return addressRange(address);
	const width = address.v6 ? 128 : 32;
	if (!/^\d{1,3}$/.test(bitsText) || Number(bitsText) > width) return null;
	const span = (ONE << BigInt(width - Number(bitsText))) - ONE;
	const lo = address.value & ~span;
	return { v6: address.v6, lo, hi: lo | span };
}

/** Parses an IP address, a CIDR prefix or an inclusive "start-end" range. */
export function parseIpRange(text: string): IpRange | null {
	const prefix = parsePrefix(text);
	if (prefix) return prefix;
	const [startText, endText, extra] = text.trim().split('-');
	if (endText === undefined || extra !== undefined) return null;
	const start = parseIp(startText);
	const end = parseIp(endText);
	if (!start || !end || start.v6 !== end.v6 || end.value < start.value) return null;
	return { v6: start.v6, lo: start.value, hi: end.value };
}

function compare(a: IpRange, b: IpRange): number {
	if (a.v6 !== b.v6) return a.v6 ? 1 : -1;
	return a.lo < b.lo ? -1 : a.lo > b.lo ? 1 : 0;
}

export function unionRanges(ranges: readonly IpRange[]): IpSet {
	const sorted = [...ranges].sort(compare);
	const out: IpRange[] = [];
	for (const range of sorted) {
		const last = out[out.length - 1];
		if (last && last.v6 === range.v6 && range.lo <= last.hi + ONE) {
			if (range.hi > last.hi) last.hi = range.hi;
		} else {
			out.push({ ...range });
		}
	}
	return out;
}

export function subtractRanges(set: IpSet, removed: IpSet): IpSet {
	const out: IpRange[] = [];
	let i = 0;
	for (const range of set) {
		while (i < removed.length && (removed[i].v6 === range.v6 ? removed[i].hi < range.lo : !removed[i].v6)) i++;
		let lo = range.lo;
		for (let j = i; j < removed.length && removed[j].v6 === range.v6 && removed[j].lo <= range.hi; j++) {
			if (removed[j].lo > lo) out.push({ v6: range.v6, lo, hi: removed[j].lo - ONE });
			lo = removed[j].hi + ONE;
		}
		if (lo <= range.hi) out.push({ v6: range.v6, lo, hi: range.hi });
	}
	return out;
}

function intersectRanges(a: IpSet, b: IpSet): IpRange[] {
	const out: IpRange[] = [];
	let i = 0;
	let j = 0;
	while (i < a.length && j < b.length) {
		const x = a[i];
		const y = b[j];
		if (x.v6 !== y.v6) {
			if (x.v6) j++;
			else i++;
			continue;
		}
		const lo = x.lo > y.lo ? x.lo : y.lo;
		const hi = x.hi < y.hi ? x.hi : y.hi;
		if (lo <= hi) out.push({ v6: x.v6, lo, hi });
		if (x.hi < y.hi) i++;
		else j++;
	}
	return out;
}

export function setContains(set: IpSet, address: IpAddress): boolean {
	let low = 0;
	let high = set.length - 1;
	while (low <= high) {
		const mid = (low + high) >> 1;
		const range = set[mid];
		if (range.v6 !== address.v6) {
			if (range.v6) high = mid - 1;
			else low = mid + 1;
		} else if (address.value < range.lo) high = mid - 1;
		else if (address.value > range.hi) low = mid + 1;
		else return true;
	}
	return false;
}

export function setsOverlap(a: IpSet, b: IpSet): boolean {
	return intersectRanges(a, b).length > 0;
}

export function setCovers(outer: IpSet, inner: IpSet): boolean {
	return subtractRanges(inner, outer).length === 0;
}

export function intersectSets(a: IpSet, b: IpSet): IpSet {
	return intersectRanges(a, b);
}

function prefixes(...list: string[]): IpSet {
	return unionRanges(list.map((text) => parsePrefix(text)!));
}

// autogroup:internet is all of IPv4 and 2000::/3, less the private,
// carrier-grade NAT and link-local ranges.
// https://tailscale.com/docs/reference/targets-and-selectors#autogroupinternet
export const INTERNET_SET: IpSet = subtractRanges(
	prefixes('0.0.0.0/0', '2000::/3'),
	prefixes('10.0.0.0/8', '100.64.0.0/10', '169.254.0.0/16', '172.16.0.0/12', '192.168.0.0/16')
);

// 4via6 subnet routes live inside Tailscale's IPv6 prefix.
const VIA6_SET = prefixes('fd7a:115c:a1e0:b1a::/64');
export const TAILNET_SET: IpSet = subtractRanges(prefixes('100.64.0.0/10', 'fd7a:115c:a1e0::/48'), VIA6_SET);

export function isTailnetAddress(address: IpAddress): boolean {
	return setContains(TAILNET_SET, address);
}

export type CompiledIpSet = { set: IpSet; error?: undefined } | { set?: undefined; error: string };

/**
 * Compiles the ipsets section on demand. Entries apply in order: "add" (or
 * no operation) contributes addresses and "remove" withdraws them.
 * https://tailscale.com/docs/features/tailnet-policy-file/ip-sets
 */
export class IpSetResolver {
	private readonly cache = new Map<string, CompiledIpSet>();
	private readonly visiting = new Set<string>();

	constructor(
		private readonly ipsets: Map<string, string[]>,
		private readonly hosts: Map<string, string>
	) {}

	has(name: string): boolean {
		return this.ipsets.has(name);
	}

	resolve(name: string): CompiledIpSet {
		const cached = this.cache.get(name);
		if (cached) return cached;
		const entries = this.ipsets.get(name);
		if (!entries) return { error: `${name} is not defined in the policy` };
		if (this.visiting.has(name)) return { error: `${name} refers to itself` };
		this.visiting.add(name);
		const compiled = this.compile(name, entries);
		this.visiting.delete(name);
		this.cache.set(name, compiled);
		return compiled;
	}

	private compile(name: string, entries: string[]): CompiledIpSet {
		let set: IpSet = [];
		let pending: IpRange[] = [];
		const flush = () => {
			if (pending.length) set = unionRanges([...set, ...pending]);
			pending = [];
		};
		for (const entry of entries) {
			const match = /^(add|remove)\s+(\S+)$/.exec(entry.trim());
			const target = match ? match[2] : entry.trim();
			const resolved = this.target(target);
			// Skipping an unreadable removal would overstate access.
			if (resolved.error !== undefined) return { error: `${name}: ${resolved.error}` };
			if (match?.[1] === 'remove') {
				flush();
				set = subtractRanges(set, resolved.set);
			} else {
				for (const range of resolved.set) pending.push(range);
			}
		}
		flush();
		return { set };
	}

	private target(target: string): CompiledIpSet {
		if (target === 'autogroup:internet') return { set: INTERNET_SET };
		if (target.startsWith('ipset:')) {
			const nested = this.resolve(target);
			return nested.error !== undefined ? { error: nested.error.replace(/^ipset:[^:]*: /, '') } : nested;
		}
		const alias = target.startsWith('host:') ? target.slice(5) : target;
		const host = this.hosts.get(alias);
		if (host === undefined && target.startsWith('host:')) return { error: `${target} is not defined` };
		const range = host !== undefined ? parsePrefix(host) : parseIpRange(target);
		return range ? { set: [range] } : { error: `cannot read "${target}"` };
	}
}
