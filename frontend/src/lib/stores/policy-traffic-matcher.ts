import { matchPorts, PROTO_ICMP, PROTO_TCP, PROTO_TSMP, PROTO_UDP, rulePorts, type RulePorts } from '#lib/policy-engine/ports';
import { allOf, type Endpoint, type PolicyModel, type Side, type Verdict } from '#lib/policy-engine/selectors';
import type { AccessEdgeMeta, GraphEdge, PolicyGraph, UnevaluatedSelector } from '#lib/policy-engine/types';
import type { NetworkLink, NetworkLinkDirection, Protocol } from '#lib/types';

export interface PolicyRuleMatch {
	edgeType: string;
	source: string;
	target: string;
	meta?: AccessEdgeMeta;
	ruleIndex: number;
	/** Traffic node the rule was matched from. */
	initiator: string;
	/** Conditions on the rule that flow data cannot confirm. */
	conditions: string[];
	/** A grant of app capabilities only, which gives no network access itself. */
	appOnly?: boolean;
	/** Tailscale's built-in allow-all rule for a policy without acls or grants. */
	isDefault?: boolean;
}

export interface PolicyEvaluation {
	matches: PolicyRuleMatch[];
	/** Selectors that could not be evaluated. Non-empty means a partial result. */
	unevaluated: UnevaluatedSelector[];
	/** Set when policy rules do not govern this traffic at all. */
	notApplicable?: string;
}

interface CompiledEdge {
	edge: GraphEdge;
	meta: AccessEdgeMeta | undefined;
	ports: RulePorts;
	appOnly: boolean;
	/** Edges sharing this key are alternatives within one rule. */
	group: string;
}

const compiledCache = new WeakMap<PolicyGraph, CompiledEdge[]>();

function compile(graph: PolicyGraph): CompiledEdge[] {
	let compiled = compiledCache.get(graph);
	if (compiled) return compiled;
	compiled = [];
	for (const edge of graph.edges) {
		if (edge.type !== 'grant' && edge.type !== 'acl' && edge.type !== 'ssh') continue;
		const meta = edge.meta as AccessEdgeMeta | undefined;
		if (edge.type === 'acl' && meta?.action && meta.action.toLowerCase() !== 'accept') continue;
		const ports = rulePorts(edge);
		const empty = ports.specs.length === 0 && ports.invalid.length === 0;
		const appOnly = edge.type === 'grant' && empty && !!meta?.app;
		if (empty && !appOnly) continue;
		const rule = meta?.ruleRef ? `${meta.ruleRef.section}[${meta.ruleRef.index}]` : edge.id;
		compiled.push({ edge, meta, ports, appOnly, group: edge.type === 'acl' ? `${rule}|${edge.target}` : rule });
	}
	compiledCache.set(graph, compiled);
	return compiled;
}

const PROTO_NUMBERS: Record<Protocol, number> = { tcp: PROTO_TCP, udp: PROTO_UDP, icmp: PROTO_ICMP, other: 0 };

function protoOf(direction: Pick<NetworkLinkDirection, 'protocol' | 'protoNumber'>): number {
	return direction.protoNumber ?? PROTO_NUMBERS[direction.protocol] ?? 0;
}

function conditionsFor(meta: AccessEdgeMeta | undefined, model: PolicyModel, src: Endpoint): string[] {
	const conditions: string[] = [];
	// An explicit srcPosture replaces defaultSrcPosture. Posture applies only
	// to traffic from devices in the tailnet.
	const posture = meta?.srcPosture?.length ? meta.srcPosture : model.definitions.defaultSrcPosture;
	if (posture.length && src.kind !== 'host' && src.kind !== 'internet') {
		conditions.push(`requires ${posture.join(' or ')}`);
	}
	if (meta?.via?.length) conditions.push(`via ${meta.via.join(', ')}`);
	return conditions;
}

interface SideResult {
	matches: Map<string, PolicyRuleMatch>;
	groups: Set<string>;
	open: Map<string, UnevaluatedSelector[]>;
}

function isNetworkMatch(match: PolicyRuleMatch): boolean {
	return !match.appOnly && match.edgeType !== 'ssh';
}

function explains(result: SideResult): boolean {
	for (const match of result.matches.values()) if (isNetworkMatch(match)) return true;
	return false;
}

/** Lower is more specific: a named rule says more about direction than "* -> *". */
function breadth(result: SideResult): number {
	let best = 3;
	for (const match of result.matches.values()) {
		if (!isNetworkMatch(match)) continue;
		best = Math.min(best, (match.source === '*' ? 1 : 0) + (match.target === '*' ? 1 : 0));
	}
	return best;
}

interface Orientation {
	/** Whether the edge's source is the likely or certain opener. */
	forward: boolean;
	/** The other side cannot open connections. */
	fixed: boolean;
}

function orientation(type: NetworkLink['trafficType'], source: Endpoint, target: Endpoint): Orientation | null {
	const toward = (isServer: (e: Endpoint) => boolean, fixed: boolean): Orientation | null =>
		isServer(source) === isServer(target) ? null : { forward: isServer(target), fixed };
	if (type === 'exit') return toward((e) => e.kind === 'internet' || e.kind === 'host', true);
	const service = toward((e) => e.kind === 'service', true);
	if (service) return service;
	// Hosts behind a subnet router can open connections, but devices usually do.
	return type === 'subnet' ? toward((e) => e.kind === 'host', false) : null;
}

/** The node that most likely opened this link, when its endpoints tell. */
export function likelyInitiator(edge: NetworkLink, source: Endpoint, target: Endpoint): string | undefined {
	const preferred = orientation(edge.trafficType, source, target);
	if (!preferred) return undefined;
	return preferred.forward ? edge.source : edge.target;
}

/** One protocol and port seen on the link, and which ways its bytes flowed. */
interface Exchange {
	proto: number;
	port?: number;
	sides: boolean[];
}

function exchanges(edge: NetworkLink, directions: NetworkLinkDirection[]): Exchange[] {
	const byKey = new Map<string, Exchange>();
	for (const direction of directions) {
		const forward = direction.source === edge.source && direction.target === edge.target;
		const proto = protoOf(direction);
		const ports: (number | undefined)[] = direction.ports.size ? [...direction.ports] : [undefined];
		for (const port of ports) {
			const key = `${proto}/${port ?? ''}`;
			const exchange = byKey.get(key) ?? { proto, port, sides: [] };
			if (!exchange.sides.includes(forward)) exchange.sides.push(forward);
			byKey.set(key, exchange);
		}
	}
	return [...byKey.values()];
}

/**
 * Match one graph link against policy access edges.
 *
 * This function is deliberately independent of Svelte stores so the direction
 * and deduplication rules can be tested with deterministic fixtures.
 */
export function evaluatePolicyForEdge(
	edge: NetworkLink,
	graph: PolicyGraph,
	model: PolicyModel,
	source: Endpoint,
	target: Endpoint
): PolicyEvaluation {
	if (edge.trafficType === 'physical') {
		return { matches: [], unevaluated: [], notApplicable: 'Policy rules do not apply to physical transport traffic.' };
	}

	const observed: NetworkLinkDirection[] = edge.directions?.length
		? edge.directions
		: [{ source: edge.source, target: edge.target, protocol: edge.protocol, ports: edge.ports }];
	const governed = observed.filter((direction) => protoOf(direction) !== PROTO_TSMP);
	if (governed.length === 0) {
		return {
			matches: [],
			unevaluated: [],
			notApplicable: "This is Tailscale's internal control traffic, which needs no policy rule."
		};
	}

	// Rules whose selectors could cover each direction, found once per link.
	const candidates = new Map<boolean, { rule: CompiledEdge; src: Verdict; dst: Verdict }[]>();
	const candidatesFor = (forward: boolean) => {
		const known = candidates.get(forward);
		if (known) return known;
		const src = forward ? source : target;
		const dst = forward ? target : source;
		const cache = new Map<string, Verdict>();
		const side = (selector: string, which: Side): Verdict => {
			const key = `${which} ${selector}`;
			let result = cache.get(key);
			if (result === undefined) {
				result = which === 'src' ? model.match(selector, 'src', src, dst) : model.match(selector, 'dst', dst, src);
				cache.set(key, result);
			}
			return result;
		};
		const found: { rule: CompiledEdge; src: Verdict; dst: Verdict }[] = [];
		for (const rule of compile(graph)) {
			const srcVerdict = side(rule.edge.source, 'src');
			if (srcVerdict === 'no') continue;
			const dstVerdict = side(rule.edge.target, 'dst');
			if (dstVerdict !== 'no') found.push({ rule, src: srcVerdict, dst: dstVerdict });
		}
		candidates.set(forward, found);
		return found;
	};

	const evaluateSide = (forward: boolean, { proto, port }: Exchange): SideResult => {
		const src = forward ? source : target;
		const initiator = forward ? edge.source : edge.target;
		const traffic = { proto, ports: port === undefined ? [] : [port] };
		const result: SideResult = { matches: new Map(), groups: new Set(), open: new Map() };

		if (model.definitions.defaultAllowAll) {
			const meta: AccessEdgeMeta = { ruleRef: { section: 'acls', index: -1 }, action: 'accept', ports: ['*'] };
			if (matchPorts(rulePorts({ type: 'acl', meta }), traffic, 'acl') === 'yes') {
				result.matches.set('default', {
					edgeType: 'acl',
					source: '*',
					target: '*',
					meta,
					ruleIndex: -1,
					initiator,
					conditions: [],
					isDefault: true
				});
			}
		}

		for (const { rule, src: srcVerdict, dst: dstVerdict } of candidatesFor(forward)) {
			const { edge: policyEdge, meta } = rule;
			const portVerdict = rule.appOnly ? 'yes' : matchPorts(rule.ports, traffic, policyEdge.type);
			const overall = allOf(srcVerdict, dstVerdict, portVerdict);
			if (overall === 'no') continue;

			if (overall === 'yes') {
				result.groups.add(rule.group);
				result.matches.set(policyEdge.id, {
					edgeType: policyEdge.type,
					source: policyEdge.source,
					target: policyEdge.target,
					meta,
					ruleIndex: meta?.ruleRef?.index ?? -1,
					initiator,
					conditions: conditionsFor(meta, model, src),
					...(rule.appOnly ? { appOnly: true } : {})
				});
				continue;
			}
			// An undecided app-only grant cannot hide a rule that allowed traffic.
			if (rule.appOnly) continue;
			const list = result.open.get(rule.group) ?? [];
			if (typeof srcVerdict !== 'string') list.push({ selector: policyEdge.source, reason: srcVerdict.unknown });
			if (typeof dstVerdict !== 'string') list.push({ selector: policyEdge.target, reason: dstVerdict.unknown });
			if (typeof portVerdict !== 'string') {
				const ref = meta?.ruleRef;
				list.push({ selector: ref ? `${ref.section}[${ref.index}]` : policyEdge.id, reason: portVerdict.unknown });
			}
			result.open.set(rule.group, list);
		}
		return result;
	};

	const matched = new Map<string, PolicyRuleMatch>();
	const matchedGroups = new Set<string>();
	const open = new Map<string, UnevaluatedSelector[]>();
	const keep = (result: SideResult, withOpen = true) => {
		for (const [id, match] of result.matches) if (!matched.has(id)) matched.set(id, match);
		for (const group of result.groups) matchedGroups.add(group);
		if (!withOpen) return;
		for (const [group, list] of result.open) open.set(group, [...(open.get(group) ?? []), ...list]);
	};

	// Stored directions say which way bytes flowed, and ingest files replies
	// under the service port. The same port in both directions is therefore
	// usually one connection and its replies.
	const preferred = orientation(edge.trafficType, source, target);
	for (const exchange of exchanges(edge, governed)) {
		if (preferred?.fixed) {
			keep(evaluateSide(preferred.forward, exchange));
			continue;
		}
		if (preferred) {
			const first = evaluateSide(preferred.forward, exchange);
			if (explains(first)) {
				keep(first);
				continue;
			}
			const second = evaluateSide(!preferred.forward, exchange);
			if (explains(second)) {
				keep(second);
				keep(first, false);
			} else {
				keep(first, exchange.sides.includes(preferred.forward));
				if (exchange.sides.includes(!preferred.forward)) keep(second);
			}
			continue;
		}
		if (exchange.sides.length === 1) {
			keep(evaluateSide(exchange.sides[0], exchange));
			continue;
		}
		const rank = (forward: boolean, result: SideResult) => {
			const opener = forward ? source : target;
			const server = forward ? target : source;
			// On a tie, a person's device more likely opened the connection to a tagged one.
			return breadth(result) * 2 + (opener.user && server.tags.length ? 0 : 1);
		};
		const [first, second] = exchange.sides
			.map((forward) => ({ result: evaluateSide(forward, exchange), forward }))
			.sort((a, b) => rank(a.forward, a.result) - rank(b.forward, b.result))
			.map((entry) => entry.result);
		keep(first);
		// The other side may still be a real connection, so its confirmed rules stay.
		keep(second, !explains(first));
	}

	const all = [...matched.values()];
	const network = all.filter(isNetworkMatch);
	// App capabilities take effect only where some rule grants network access.
	const matches = network.length ? [...network, ...all.filter((m) => !isNetworkMatch(m))] : all.filter((m) => !m.appOnly);

	const unevaluated = new Map<string, UnevaluatedSelector>();
	for (const [group, list] of open) {
		if (matchedGroups.has(group)) continue;
		for (const item of list) unevaluated.set(`${item.selector}\n${item.reason}`, item);
	}
	return { matches, unevaluated: [...unevaluated.values()] };
}
