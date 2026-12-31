import { writable, get } from 'svelte/store';
import { APIError } from '#lib/services/api-service';
import {
	tailscaleService,
	type AggregatedFlow,
	type AggregatedFlowsResponse,
	type GraphQuery,
	type ServerGraph,
	type ServerGraphDevice
} from '#lib/services/tailscale-service';
import type { Device, DeviceScope, NetworkLink, NetworkNode, TrafficType } from '#lib/types';
import type { RenderModel } from '#lib/graph/aggregate';
import { collapsedServerGraph, linkEndpoints, matchBitmap, serverNodes, serverRenderModel } from '#lib/graph/server-graph';
import { convertAggregatedFlowsToNetworkLogs } from '#lib/utils/aggregate-logs';
import { servedWindow } from '#lib/utils/hourly-only';
import { processNetworkLogs } from '#lib/utils/network-processor';
import { hasDeviceScope, nodeMatchesDeviceScope } from '#lib/utils/device-scope';
import { buildNodeSearchIndex, searchNodeIds, type NodeSearchIndex } from '#lib/utils/node-search-index';
import { parsePortQuery, type PortQuery } from '#lib/utils/search-query';
import { hiddenMatchTypes } from '#lib/utils/hidden-matches';
import { resolveLinkedNode } from '#lib/utils/investigation-url';
import { missingTypes, trafficTypeScope, type TrafficTypeScope } from './traffic-type-scope';
import type { HiddenTrafficFilters } from './hidden-traffic';
import { appliedNarrowing, partialFlows } from './partial-flows';

// Longer bitmaps risk proxy URL limits; such a search loads the full graph.
const MAX_MATCH_CHARS = 6000;

export interface GraphModel {
	model: RenderModel;
	devices: Map<string, NetworkNode>;
}

export interface GraphStats {
	totalNodes: number;
	totalConnections: number;
	totalBytes: number;
	tailscaleNodes: number;
	externalNodes: number;
}

// What the shared graph stores show while the server groups the graph.
export interface GroupedView extends GraphModel {
	key: string;
	collapsed: RenderModel;
	opened: { id: string; label: string }[];
	nodes: NetworkNode[];
	edges: NetworkLink[];
	matched: NetworkNode[];
	stats: GraphStats;
}

export interface Narrowing {
	search: string;
	deviceScope: DeviceScope | null;
}

export type LoadState = { state: 'idle' } | { state: 'loading' } | { state: 'error'; message: string };

export const groupedView = writable<GroupedView | null>(null);
// Server totals for nodes of a narrowed view that is otherwise complete.
export const serverTotals = writable<Map<string, ServerGraphDevice> | null>(null);
export const detailState = writable<LoadState>({ state: 'idle' });
export const narrowState = writable<LoadState>({ state: 'idle' });

interface Host {
	addDevices: (devices: Device[], list: ServerGraphDevice[], flows: AggregatedFlow[]) => Device[];
	// `detail` replaces `flows` for the panels that read per-flow data.
	publish: (devices: Device[], flows: AggregatedFlow[], start: Date, end: Date, detail?: AggregatedFlow[]) => void;
	useNames: (names: NonNullable<ServerGraph['names']>) => void;
	// `keep` holds for later loads too; otherwise only this view loads whole.
	loadFull: (keep: boolean) => void;
	select: (node: string) => void;
}

interface Directory {
	ids: string[];
	digest: string;
	nodes: NetworkNode[];
	index: NodeSearchIndex;
}

export interface SessionInput {
	start: Date;
	end: Date;
	scope: TrafficTypeScope;
	overview: AggregatedFlowsResponse;
	devices: Device[];
	services: Record<string, { name: string; addrs: string[]; tags?: string[] }>;
	records: Record<string, { addrs: string[]; comment?: string }>;
}

interface Resolved {
	key: string;
	narrowing: Narrowing;
	query: GraphQuery;
	response: AggregatedFlowsResponse;
	matched: Set<string>;
}

interface Session extends SessionInput {
	// The window the flows cover. Requests keep the requested one.
	served: { start: Date; end: Date };
	snapshot: string;
	directory: Directory | null;
	view: Resolved;
	known: Map<string, NetworkNode>;
	selectionKey: string;
}

let host: Host;
let session: Session | null = null;
let narrowController: AbortController | null = null;
let pendingNarrowKey = '';
let pendingDetailKey = '';
let detailController: AbortController | null = null;
let selection: { node: string | null; edge: string | null } = { node: null, edge: null };
let shownViews = 0;

export function bindServerGraph(next: Host) {
	host = next;
}

export function serverGraphActive(): boolean {
	return session !== null;
}

export function serverGraphNarrowKey(): string | null {
	return session ? session.view.key : null;
}

export function narrowKey(n: Narrowing): string {
	const search = n.search.trim();
	if (!search && !hasDeviceScope(n.deviceScope)) return '';
	return JSON.stringify([search, n.deviceScope]);
}

function message(err: unknown): string {
	return err instanceof Error ? err.message : 'Request failed';
}

function abort(controller: AbortController | null) {
	controller?.abort();
	return null;
}

function resetLoads() {
	narrowController = abort(narrowController);
	detailController = abort(detailController);
	detailState.set({ state: 'idle' });
	narrowState.set({ state: 'idle' });
}

export function endServerGraph() {
	session = null;
	hiddenCache = null;
	resetLoads();
	groupedView.set(null);
	serverTotals.set(null);
	partialFlows.set(null);
	appliedNarrowing.set(null);
}

async function request(s: Session, query: GraphQuery, signal?: AbortSignal): Promise<AggregatedFlowsResponse> {
	const response = await tailscaleService.getAggregatedFlows(s.start, s.end, s.scope ?? undefined, signal, {
		...query,
		snapshot: s.snapshot
	});
	if (!response.graph) throw new Error('The server did not return graph data');
	s.snapshot = response.graph.snapshot;
	return response;
}

function graphDevices(graph: ServerGraph): ServerGraphDevice[] {
	return [...graph.devices, ...(graph.flowDevices ?? []), ...(graph.peak ? [graph.peak] : [])];
}

function nodesOf(s: Session, list: ServerGraphDevice[], flows: AggregatedFlow[] = []): Map<string, NetworkNode> {
	s.devices = host.addDevices(s.devices, list, flows);
	return serverNodes(list, s.devices, s.services, s.records);
}

function portsParam(ports: PortQuery): string {
	return ports.ranges.map(([from, to]) => (from === to ? `${from}` : `${from}-${to}`)).join(',');
}

// Starts showing a server-grouped graph. Resolves false when the caller
// should load the full graph instead.
export async function startServerGraph(input: SessionInput, narrowing: Narrowing, signal: AbortSignal): Promise<boolean> {
	const graph = input.overview.graph!;
	const s: Session = {
		...input,
		...(graph.names ?? {}),
		served: servedWindow(input.start, input.end, input.overview.metadata?.hourlyOnly),
		snapshot: graph.snapshot,
		directory: null,
		view: { key: '', narrowing, query: { mode: 'auto' }, response: input.overview, matched: new Set() },
		known: new Map(),
		selectionKey: ''
	};
	const resolved = await resolveView(s, narrowing, signal);
	if (signal.aborted) return true;
	if (!resolved) return false;
	const detail = await resolveDetail(s, resolved, signal);
	if (signal.aborted) return true;
	resetLoads();
	session = s;
	if (graph.names) host.useNames(graph.names);
	show(s, resolved, detail);
	void syncSelection();
	return true;
}

async function directoryOf(s: Session, signal: AbortSignal): Promise<Directory> {
	if (s.directory) return s.directory;
	const { graph } = await request(s, { mode: 'nodes' }, signal);
	const nodes = [...nodesOf(s, graph!.devices).values()];
	s.directory = { ids: graph!.devices.map((d) => d.id), digest: graph!.digest ?? '', nodes, index: buildNodeSearchIndex(nodes) };
	return s.directory;
}

// Nothing matched. The overview's flows go through the ordinary filters,
// which drop them all and keep the usual empty messages.
function emptyView(s: Session, key: string, narrowing: Narrowing): Resolved {
	const response: AggregatedFlowsResponse = {
		...s.overview,
		graph: { mode: 'full', snapshot: s.snapshot, devices: graphDevices(s.overview.graph!) },
		metadata: { ...s.overview.metadata, truncated: false }
	};
	return { key, narrowing, query: { mode: 'auto' }, response, matched: new Set() };
}

async function resolveView(s: Session, input: Narrowing, signal: AbortSignal, retry = true): Promise<Resolved | null> {
	const key = narrowKey(input);
	const narrowing = { search: input.search, deviceScope: input.deviceScope };
	if (!key) return { key, narrowing, query: { mode: 'auto' }, response: s.overview, matched: new Set() };
	const searching = narrowing.search.trim() !== '';
	const ports = parsePortQuery(narrowing.search);
	const query: GraphQuery = { mode: 'auto', openMatched: searching };
	let matched = new Set<string>();

	if (ports) {
		if (ports.ranges.length === 0) return emptyView(s, key, narrowing);
		query.ports = portsParam(ports);
	}
	if (!ports || hasDeviceScope(narrowing.deviceScope)) {
		const directory = await directoryOf(s, signal);
		const found = ports ? null : searchNodeIds(directory.index, narrowing.search);
		for (const node of directory.nodes) {
			if (found && !found.has(node.id)) continue;
			if (nodeMatchesDeviceScope(node, narrowing.deviceScope)) matched.add(node.id);
		}
		if (matched.size === 0) return emptyView(s, key, narrowing);
		const bits = matchBitmap(directory.ids, matched);
		if (bits.length > MAX_MATCH_CHARS) return null;
		query.match = { digest: directory.digest, bits };
	}

	let response: AggregatedFlowsResponse;
	try {
		response = await request(s, query, signal);
	} catch (err) {
		if (retry && err instanceof APIError && err.status === 409) {
			s.directory = null;
			return resolveView(s, input, signal, false);
		}
		throw err;
	}
	if (!response.flows?.length) return emptyView(s, key, narrowing);
	if (ports) {
		// Both ends of a connection on a matching port count as matches.
		const ends = graphDevices(response.graph!).map((d) => d.id);
		matched = new Set(query.match ? ends.filter((id) => matched.has(id)) : ends);
	}
	return { key, narrowing, query, response, matched };
}

function selectionKey(): string {
	if (selection.node) return `n:${selection.node}`;
	if (selection.edge) return `e:${selection.edge}`;
	return '';
}

interface Detail {
	key: string;
	response: AggregatedFlowsResponse;
	// Every flow of the selection, including those outside a narrowed view.
	all: AggregatedFlow[];
	alias?: string;
}

// A narrowed view already holds every flow of a matched node.
function needsDetail(view: Resolved): boolean {
	if (!selectionKey()) return false;
	if (view.response.graph!.mode === 'grouped') return true;
	if (!view.key) return false;
	if (selection.node) return !view.matched.has(selection.node);
	const pair = linkEndpoints(selection.edge!);
	return !!pair && !view.matched.has(pair[0]) && !view.matched.has(pair[1]);
}

async function resolveDetail(s: Session, view: Resolved, signal: AbortSignal): Promise<Detail | null> {
	if (!needsDetail(view)) return null;
	const key = selectionKey();
	let query: GraphQuery;
	if (selection.node) {
		query = { mode: 'detail', node: selection.node };
	} else {
		const pair = linkEndpoints(selection.edge!);
		if (!pair) return null;
		query = { mode: 'detail', node: pair[0], peer: pair[1] };
	}
	// The table applies a port search to a selection too.
	query.ports = view.query.ports;
	let response = await request(s, query, signal);
	let alias: string | undefined;
	if (selection.node && !response.flows?.length) {
		// A link may name a device by address or hostname.
		const wanted = selection.node;
		const id = resolveLinkedNode((await directoryOf(s, signal)).nodes, wanted, s);
		if (id && id !== wanted) {
			alias = id;
			response = await request(s, { ...query, node: id }, signal);
		}
	}
	const all = response.flows || [];
	if (!view.key) return { key, response, all, alias };
	s.devices = host.addDevices(s.devices, [], all);

	// A narrowed view holds only the flows it was narrowed to.
	const nodeOf = new Map<string, string>();
	for (const device of response.graph!.devices) {
		for (const endpoint of device.endpoints ?? [device.id]) nodeOf.set(endpoint, device.id);
	}
	const kept = new Set<string>();
	const flows = all.filter((flow) => {
		const src = nodeOf.get(flow.srcNodeId) ?? flow.srcNodeId;
		const dst = nodeOf.get(flow.dstNodeId) ?? flow.dstNodeId;
		if (!view.matched.has(src) && !view.matched.has(dst)) return false;
		kept.add(src);
		kept.add(dst);
		return true;
	});
	const totals = new Map(graphDevices(view.response.graph!).map((d) => [d.id, d]));
	const devices = response.graph!.devices.filter((d) => kept.has(d.id)).map((d) => totals.get(d.id) ?? d);
	return { key, all, alias, response: { ...response, flows, graph: { ...response.graph!, devices } } };
}

function setCoverage(view: Resolved) {
	const { truncated, totalCount, count } = view.response.metadata ?? {};
	if (!truncated || !totalCount) {
		partialFlows.set(null);
		return;
	}
	partialFlows.set({ shown: count, total: totalCount });
}

function show(s: Session, view: Resolved, detail: Detail | null) {
	s.view = view;
	s.selectionKey = '';
	const graph = view.response.graph!;
	const flows = view.response.flows || [];

	if (graph.mode !== 'grouped') {
		s.devices = host.addDevices(s.devices, graph.devices, flows);
		groupedView.set(null);
		partialFlows.set(null);
		serverTotals.set(new Map(graph.devices.map((d) => [d.id, d])));
		appliedNarrowing.set(view.narrowing);
		publishDetail(s, detail);
		return;
	}

	// Includes the busiest node, so the header's peak is right.
	s.known = nodesOf(s, graphDevices(graph), flows);
	const collapsed = serverRenderModel(collapsedServerGraph(graph), s.known);
	const opened = (graph.groups ?? []).filter((g) => g.expanded).map((g) => ({ id: g.id, label: g.label }));
	const model = opened.length > 0 ? serverRenderModel(graph, s.known) : collapsed;
	serverTotals.set(null);
	appliedNarrowing.set(view.narrowing);
	publishGrouped(
		s,
		{
			// Groups hide changes among their members, so every new result
			// redraws.
			key: String(++shownViews),
			collapsed,
			opened,
			model,
			devices: s.known,
			nodes: [],
			edges: [],
			matched: [],
			stats: graph.stats!
		},
		detail
	);
}

function publishGrouped(s: Session, base: GroupedView, detail: Detail | null) {
	const viewFlows = s.view.response.flows || [];
	const flows = detail ? detail.response.flows || [] : viewFlows;
	if (detail) {
		for (const [id, node] of nodesOf(s, detail.response.graph!.devices, flows)) s.known.set(id, node);
	}
	s.selectionKey = detail?.alias ? `n:${detail.alias}` : (detail?.key ?? '');
	const logs = convertAggregatedFlowsToNetworkLogs(flows, s.served.start, s.served.end);
	const edges = processNetworkLogs(logs, s.devices, s.services, s.records).links;
	const nodes = [...s.known.values()];
	groupedView.set({ ...base, devices: s.known, nodes, edges, matched: nodes.filter((n) => s.view.matched.has(n.id)) });
	if (detail) partialFlows.set(null);
	else setCoverage(s.view);
	// The graph keeps the view's flows: an empty list reads as an empty
	// window, and a selection may lie outside the view.
	host.publish(s.devices, viewFlows, s.served.start, s.served.end, detail?.all);
	if (detail?.alias) host.select(detail.alias);
}

// Re-resolves the view after the search or device scope changed.
export async function narrowServerGraph(narrowing: Narrowing, force = false) {
	const s = session;
	if (!s) return;
	const key = narrowKey(narrowing);
	if (!force && narrowController && key === pendingNarrowKey) return;
	if (!force && key === s.view.key) {
		narrowController = abort(narrowController);
		if (get(narrowState).state !== 'idle') narrowState.set({ state: 'idle' });
		return;
	}
	abort(narrowController);
	const controller = (narrowController = new AbortController());
	pendingNarrowKey = key;
	narrowState.set({ state: 'loading' });
	try {
		const view = await resolveView(s, narrowing, controller.signal);
		if (controller.signal.aborted || session !== s) return;
		if (!view) {
			host.loadFull(false);
			return;
		}
		const detail = await resolveDetail(s, view, controller.signal);
		if (controller.signal.aborted || session !== s) return;
		detailController = abort(detailController);
		detailState.set({ state: 'idle' });
		narrowController = null;
		show(s, view, detail);
		narrowState.set({ state: 'idle' });
		void syncSelection();
	} catch (err) {
		if (controller.signal.aborted || session !== s) return;
		narrowController = null;
		narrowState.set({ state: 'error', message: message(err) });
	}
}

export function selectInServerGraph(node: string | null, edge: string | null) {
	selection = { node, edge };
	void syncSelection();
}

function publishDetail(s: Session, detail: Detail | null) {
	const view = get(groupedView);
	if (view) {
		publishGrouped(s, view, detail);
		return;
	}
	s.selectionKey = detail?.alias ? `n:${detail.alias}` : (detail?.key ?? '');
	host.publish(s.devices, s.view.response.flows || [], s.served.start, s.served.end, detail?.all);
	if (detail?.alias) host.select(detail.alias);
}

export async function syncSelection(force = false) {
	const s = session;
	if (!s) return;
	const view = s.view;
	const key = needsDetail(view) ? selectionKey() : '';
	if (!force && key === s.selectionKey && !detailController) return;
	if (!force && detailController && key === pendingDetailKey) return;
	detailController = abort(detailController);
	if (!key || key === s.selectionKey) {
		detailState.set({ state: 'idle' });
		if (!key && s.selectionKey) publishDetail(s, null);
		return;
	}
	const controller = (detailController = new AbortController());
	pendingDetailKey = key;
	detailState.set({ state: 'loading' });
	try {
		const detail = await resolveDetail(s, view, controller.signal);
		if (controller.signal.aborted || session !== s) return;
		detailController = null;
		if (detail) publishDetail(s, detail);
		detailState.set({ state: 'idle' });
	} catch (err) {
		if (controller.signal.aborted || session !== s) return;
		detailController = null;
		detailState.set({ state: 'error', message: message(err) });
	}
}

// Fetches the grouped graph with the given groups open.
export async function expandServerGroups(open: string[], boundary: string): Promise<GraphModel | null> {
	const s = session;
	if (!s) return null;
	const current = s.view;
	const { graph } = await request(s, { ...current.query, openMatched: false, expand: open, boundary });
	if (session !== s || s.view !== current) return null;
	const nodes = nodesOf(s, graph!.devices);
	for (const [id, node] of nodes) s.known.set(id, node);
	const view = get(groupedView);
	if (view) {
		const all = [...s.known.values()];
		groupedView.set({ ...view, nodes: all, matched: all.filter((n) => s.view.matched.has(n.id)) });
	}
	return { model: serverRenderModel(graph!, nodes), devices: nodes };
}

type HiddenSource = Omit<SessionInput, 'overview' | 'scope'>;
let hiddenCache: { source: HiddenSource; key: string; network: Promise<{ nodes: NetworkNode[]; links: NetworkLink[] }> } | null = null;

async function hiddenNetwork(source: HiddenSource, off: TrafficType[], ports: PortQuery | null) {
	const { graph } = await tailscaleService.getAggregatedFlows(source.start, source.end, off.length ? off : undefined, undefined, {
		mode: 'types',
		ports: ports ? portsParam(ports) : undefined
	});
	if (!graph) throw new Error('The server did not return graph data');
	const devices = host.addDevices(source.devices, graph.devices, []);
	const nodes = serverNodes(graph.devices, devices, source.services, source.records);
	// The server already kept only connections on these ports.
	const seen = new Set(ports ? [ports.ranges[0][0]] : []);
	const links: NetworkLink[] = [];
	for (const device of graph.devices) {
		for (const type of device.types ?? []) {
			links.push({ source: device.id, target: device.id, trafficType: type as TrafficType, ports: seen } as NetworkLink);
		}
	}
	return { nodes: [...nodes.values()], links };
}

// Which switched-off types hold a match, from a per-node list of the types
// each node has. Avoids downloading those types' flows on a large tailnet.
export async function hiddenServerTypes(source: HiddenSource, filters: HiddenTrafficFilters): Promise<TrafficType[]> {
	const off = missingTypes(trafficTypeScope(filters.trafficTypes));
	const ports = parsePortQuery(filters.search);
	if (ports && ports.ranges.length === 0) return [];
	const key = `${off.join(',')}|${ports ? portsParam(ports) : ''}`;
	if (hiddenCache?.source !== source || hiddenCache.key !== key) {
		const entry = { source, key, network: hiddenNetwork(source, off, ports) };
		hiddenCache = entry;
		entry.network.catch(() => {
			if (hiddenCache === entry) hiddenCache = null;
		});
	}
	return hiddenMatchTypes(await hiddenCache.network, filters);
}

export function serverGraphSource(): SessionInput | null {
	return session;
}

export function loadFullGraph() {
	host.loadFull(true);
}
