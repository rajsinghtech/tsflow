import type { AccessEdgeMeta, GraphEdge } from './types';

export const PROTO_ICMP = 1;
export const PROTO_TCP = 6;
export const PROTO_UDP = 17;
export const PROTO_ICMPV6 = 58;
export const PROTO_TSMP = 99;
const PROTO_SCTP = 132;

// Names accepted by tailscale.com/types/ipproto.
const PROTOCOLS = new Map(Object.entries({
	icmp: 1,
	icmpv4: 1,
	igmp: 2,
	ipv4: 4,
	'ip-in-ip': 4,
	tcp: 6,
	egp: 8,
	igp: 9,
	udp: 17,
	dccp: 33,
	gre: 47,
	esp: 50,
	ah: 51,
	icmpv6: 58,
	'ipv6-icmp': 58,
	tsmp: 99,
	sctp: 132
}));

export interface PortSpec {
	/** IANA protocol number, or 0 for the default TCP, UDP and ICMP. */
	proto: number;
	/** Unset for every port. */
	ports?: { first: number; last: number };
}

export interface RulePorts {
	specs: PortSpec[];
	invalid: string[];
}

/** Observed traffic in one direction. proto 0 means unknown. */
export interface ObservedTraffic {
	proto: number;
	ports: Iterable<number>;
}

export type PortVerdict = 'yes' | 'no' | { unknown: string };

export function parseProtocol(raw: string | number): number | null {
	const text = String(raw).trim().toLowerCase();
	if (/^\d{1,3}$/.test(text)) {
		const n = Number(text);
		return n >= 1 && n <= 255 ? n : null;
	}
	return PROTOCOLS.get(text) ?? null;
}

function parsePorts(text: string): PortSpec['ports'] | 'all' | null {
	if (text === '*') return 'all';
	const match = /^(\d+)(?:-(\d+))?$/.exec(text);
	if (!match) return null;
	const first = Number(match[1]);
	const last = match[2] === undefined ? first : Number(match[2]);
	return first >= 1 && last >= first && last <= 65535 ? { first, last } : null;
}

function spec(proto: number, ports: PortSpec['ports'] | 'all'): PortSpec {
	return ports === 'all' ? { proto } : { proto, ports };
}

/**
 * Parses one grant "ip" entry: "*", "<ports>", "<proto>:*" or "<proto>:<ports>".
 * https://tailscale.com/docs/reference/syntax/grants
 */
export function parseGrantIp(raw: string): PortSpec | null {
	const text = raw.trim();
	const colon = text.indexOf(':');
	const protoText = colon === -1 ? '*' : text.slice(0, colon);
	const proto = protoText === '*' ? 0 : parseProtocol(protoText);
	const ports = parsePorts(colon === -1 ? text : text.slice(colon + 1));
	return proto === null || !ports ? null : spec(proto, ports);
}

export function rulePorts(edge: Pick<GraphEdge, 'type' | 'meta'>): RulePorts {
	const meta = edge.meta as AccessEdgeMeta | undefined;
	const result: RulePorts = { specs: [], invalid: [] };
	if (edge.type === 'grant') {
		for (const raw of meta?.ip ?? []) {
			const parsed = parseGrantIp(raw);
			if (parsed) result.specs.push(parsed);
			else result.invalid.push(raw);
		}
	} else if (edge.type === 'acl') {
		const protoText = meta?.proto === undefined || meta.proto === null ? '' : String(meta.proto).trim();
		const proto = protoText === '' || protoText === '*' ? 0 : parseProtocol(protoText);
		if (proto === null) {
			result.invalid.push(`proto ${protoText}`);
			return result;
		}
		for (const raw of meta?.ports?.length ? meta.ports : ['*']) {
			const ports = parsePorts(raw);
			if (ports) result.specs.push(spec(proto, ports));
			else result.invalid.push(raw === '__invalid__' ? 'invalid port' : raw);
		}
	} else if (edge.type === 'ssh') {
		result.specs.push({ proto: PROTO_TCP, ports: { first: 22, last: 22 } });
	}
	return result;
}

function hasPorts(proto: number): boolean {
	return proto === PROTO_TCP || proto === PROTO_UDP || proto === PROTO_SCTP;
}

function matchSpec(rule: PortSpec, proto: number, ports: number[]): PortVerdict {
	const portVerdict: PortVerdict = !rule.ports
		? 'yes'
		: ports.length === 0
			? { unknown: 'no port was recorded for this traffic' }
			: ports.some((port) => port >= rule.ports!.first && port <= rule.ports!.last)
				? 'yes'
				: 'no';
	if (portVerdict === 'no') return 'no';
	if (proto === 0) {
		// Exit traffic records no protocol. "*" is as wide as a rule gets.
		if (rule.proto === 0 && !rule.ports) return 'yes';
		return { unknown: 'no protocol was recorded for this traffic' };
	}
	const covered = rule.proto === 0 ? proto === PROTO_TCP || proto === PROTO_UDP : rule.proto === proto;
	if (!covered) return 'no';
	return portVerdict;
}

export function matchPorts(rule: RulePorts, traffic: ObservedTraffic, kind: GraphEdge['type']): PortVerdict {
	const { proto } = traffic;
	if (rule.specs.length > 0 && kind !== 'ssh' && (proto === PROTO_ICMP || proto === PROTO_ICMPV6)) {
		// "If traffic is allowed for a given pair of IP addresses, then ICMP
		// will also be allowed." https://tailscale.com/docs/reference/syntax/policy-file
		return 'yes';
	}
	const ports = [...traffic.ports];
	let unknown: PortVerdict | null = rule.invalid.length
		? { unknown: `cannot read port rule "${rule.invalid[0]}"` }
		: null;
	for (const entry of rule.specs) {
		if (proto !== 0 && !hasPorts(proto) && entry.proto !== proto) continue;
		const verdict = matchSpec(entry, proto, ports);
		if (verdict === 'yes') return 'yes';
		if (verdict !== 'no') unknown ??= verdict;
	}
	return unknown ?? 'no';
}
