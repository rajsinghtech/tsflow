import { derived, get } from 'svelte/store';
import { policyGraph, tailnetUsers } from './policy-store';
import { services } from './network-store';
import { makeEndpoint, policyTags, PolicyModel, serviceSelector, type Endpoint } from '#lib/policy-engine/selectors';
import { parseIp } from '#lib/policy-engine/ip-set';
import { activeTailnet, hrefWithTailnet } from '#lib/services/tailnet-query';
import type { NetworkLink, NetworkNode } from '#lib/types';
import { evaluatePolicyForEdge, likelyInitiator, type PolicyEvaluation } from './policy-traffic-matcher';
export type { PolicyEvaluation, PolicyRuleMatch } from './policy-traffic-matcher';

type ServiceMap = Record<string, { name: string; addrs: string[]; tags?: string[] }>;

export const policyModel = derived([policyGraph, tailnetUsers], ([$graph, $users]) =>
	$graph ? { graph: $graph, model: new PolicyModel($graph, { users: $users }) } : null
);

function nodeAddresses(node: NetworkNode, service?: ServiceMap[string]): string[] {
	return [...new Set([...(node.device?.addresses ?? []), ...(service?.addrs ?? []), ...(node.ips ?? [])])];
}

function findService(node: NetworkNode, serviceMap: ServiceMap): [string, ServiceMap[string]] | null {
	if (!node.isVIPService) return null;
	for (const [name, service] of Object.entries(serviceMap)) {
		if (serviceSelector(name) === node.id) return [serviceSelector(name), service];
	}
	return null;
}

// node.tags also holds address categories such as "tailscale"; only "tag:"
// entries are policy tags.
export function endpointForNode(node: NetworkNode, serviceMap: ServiceMap = {}): Endpoint {
	const service = findService(node, serviceMap);
	if (service) return makeEndpoint({ service: service[0], tags: service[1].tags, ips: nodeAddresses(node, service[1]) });
	return makeEndpoint({
		tags: node.device?.tags ?? node.tags,
		user: node.user,
		external: node.device?.isExternal,
		ips: nodeAddresses(node),
		internet: node.id === 'internet'
	});
}

export function evaluatePolicyForLink(edge: NetworkLink, src: NetworkNode, dst: NetworkNode): PolicyEvaluation | null {
	const current = get(policyModel);
	if (!current) return null;
	const serviceMap = get(services);
	return evaluatePolicyForEdge(edge, current.graph, current.model, endpointForNode(src, serviceMap), endpointForNode(dst, serviceMap));
}

/** The selector that best stands for a traffic node in the access query. */
export function policySelectorForNode(node: NetworkNode): string | null {
	const service = findService(node, get(services));
	if (service) return service[0];
	const address = nodeAddresses(node).find((ip) => parseIp(ip));
	if (address) return address;
	return policyTags(node.tags)[0] ?? (node.user || null);
}

/** Link to the access query for the side that opened this connection. */
export function policyGraphHref(edge: NetworkLink, src: NetworkNode, dst: NetworkNode, evaluation: PolicyEvaluation | null): string | null {
	const serviceMap = get(services);
	const likely = likelyInitiator(edge, endpointForNode(src, serviceMap), endpointForNode(dst, serviceMap));
	const initiator = evaluation?.matches[0]?.initiator ?? likely ?? edge.directions?.[0]?.source ?? edge.source;
	const [first, second] = initiator === dst.id ? [dst, src] : [src, dst];
	let selector = policySelectorForNode(first);
	let direction = 'outbound';
	if (!selector) {
		selector = policySelectorForNode(second);
		direction = 'inbound';
	}
	if (!selector) return null;
	return hrefWithTailnet(`/policy?query=${encodeURIComponent(selector)}&direction=${direction}`, activeTailnet());
}
