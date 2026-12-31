import { writable, derived, get } from 'svelte/store';
import type { Device, DeviceScope, NetworkLog, NetworkNode, NetworkLink, TrafficType } from '#lib/types';
import { tailscaleService, type AggregatedFlow } from '#lib/services';
import { convertAggregatedFlowsToNetworkLogs } from '#lib/utils/aggregate-logs';
import { servedWindow } from '#lib/utils/hourly-only';
import { processNetworkLogs } from '#lib/utils/network-processor';
import { withLinkTotals } from '#lib/utils/node-link-totals';
import { isValidIPv4, isIPv6 } from '#lib/utils/ip-utils';
import { nodeMatchesDeviceScope, hasDeviceScope } from '#lib/utils/device-scope';
import { buildNodeSearchIndex, searchNodeIds } from '#lib/utils/node-search-index';
import { parsePortQuery, portMatches } from '#lib/utils/search-query';
import { filterStore, debouncedFilterStore } from './filter-store';
import { uiStore } from './ui-store';
import { dataSourceStore, queryTimeWindow } from './data-source-store';
import { createLiveRefresh } from './live-refresh';
import { missingTypes, scopeCovers, trafficTypeScope, type TrafficTypeScope } from './traffic-type-scope';
import { setHiddenTrafficFinder } from './hidden-traffic';
import { hiddenMatchTypes } from '#lib/utils/hidden-matches';

// Last updated timestamp
export const lastUpdated = writable<Date | null>(null);
// Whether the graph itself has loaded. Analytics stats set lastUpdated too.
export const networkLoaded = writable(false);

// Raw data stores
export const devices = writable<Device[]>([]);
export const networkLogs = writable<NetworkLog[]>([]); // Used for graph aggregate data
export const rawLogs = writable<NetworkLog[]>([]); // Used for LogViewer (always full detail with ports)
export const services = writable<Record<string, { name: string; addrs: string[]; tags?: string[] }>>({});
export const records = writable<Record<string, { addrs: string[]; comment?: string }>>({});

// Processed network data
export const processedNetwork = derived(
	[networkLogs, devices, services, records],
	([$logs, $devices, $services, $records]) => {
		return processNetworkLogs($logs, $devices, $services, $records);
	}
);

// First, filter edges by traffic type to determine which nodes should be visible
// Uses debouncedFilterStore to avoid re-running expensive graph filtering on every keystroke
// A port: search belongs here too, because a port is a property of the
// connection. Node totals then count only the matching connections.
const trafficFilteredEdges = derived([processedNetwork, debouncedFilterStore], ([$network, $filters]) => {
	const ports = parsePortQuery($filters.search);
	return $network.links.filter((link) => {
		// Traffic type filter — only show selected types. Empty means show none.
		if ($filters.trafficTypes.length === 0) return false;
		if (ports && !portMatches(ports, link.ports)) return false;
		return $filters.trafficTypes.includes(link.trafficType);
	});
});

// Nodes with TX, RX, totals, and connections counted over the selected traffic
// types only, so a node card agrees with its edges and the header.
const countedNodes = derived([processedNetwork, trafficFilteredEdges], ([$network, $edges]) =>
	withLinkTotals($network.nodes, $edges)
);

// Get node IDs that have at least one connection after traffic type filtering
const nodesWithTrafficConnections = derived(trafficFilteredEdges, ($edges) => {
	const nodeIds = new Set<string>();
	$edges.forEach((edge) => {
		nodeIds.add(edge.source);
		nodeIds.add(edge.target);
	});
	return nodeIds;
});

function viewIsNarrowed(search: string, scope: DeviceScope | null): boolean {
	return search.trim() !== '' || hasDeviceScope(scope);
}

// Prepared once per graph update so a tag or login search does not re-walk
// every device field on each keystroke. At ~20k nodes the scan stays on the
// lowercase fields built here.
const nodeSearchIndex = derived(processedNetwork, ($network) => buildNodeSearchIndex($network.nodes));

// Primary matched nodes (nodes directly matching the search query)
export const primaryMatchedNodes = derived(
	[countedNodes, debouncedFilterStore, nodesWithTrafficConnections, nodeSearchIndex],
	([$nodes, $filters, $connectedNodeIds, $index]) => {
		// A port search already narrowed the connections, so both ends match.
		const matchedIds = parsePortQuery($filters.search) ? null : searchNodeIds($index, $filters.search);
		return $nodes.filter((node) => {
			if (!$connectedNodeIds.has(node.id)) return false;
			if (matchedIds && !matchedIds.has(node.id)) return false;
			return nodeMatchesDeviceScope(node, $filters.deviceScope);
		});
	}
);

// Nodes the current search matched directly. Empty when the box is empty,
// so a blank search does not highlight the whole graph.
export const searchMatchedNodeIds = derived(
	[primaryMatchedNodes, debouncedFilterStore],
	([$primary, $filters]) => {
		if (!$filters.search.trim()) return new Set<string>();
		return new Set($primary.map((node) => node.id));
	}
);

// Get IDs of nodes connected to primary matches
const connectedToMatchedNodes = derived(
	[primaryMatchedNodes, trafficFilteredEdges],
	([$primaryNodes, $edges]) => {
		const primaryIds = new Set($primaryNodes.map((n) => n.id));
		const connectedIds = new Set<string>();

		// If no search filter, no need to expand - primaryIds contains all valid nodes
		if (primaryIds.size === 0) return connectedIds;

		// Find all nodes connected to primary matches
		$edges.forEach((edge) => {
			if (primaryIds.has(edge.source)) {
				connectedIds.add(edge.target);
			}
			if (primaryIds.has(edge.target)) {
				connectedIds.add(edge.source);
			}
		});

		return connectedIds;
	}
);

// Filtered nodes: primary matches + their connected nodes
export const filteredNodes = derived(
	[countedNodes, primaryMatchedNodes, connectedToMatchedNodes, nodesWithTrafficConnections, debouncedFilterStore],
	([$countedNodes, $primaryNodes, $connectedIds, $connectedNodeIds, $filters]) => {
		const primaryIds = new Set($primaryNodes.map((n) => n.id));

		// If nothing narrows the view, return all nodes with connections
		if (!viewIsNarrowed($filters.search, $filters.deviceScope)) {
			return $countedNodes.filter((node) => $connectedNodeIds.has(node.id));
		}

		// Return primary matches + connected nodes
		return $countedNodes.filter((node) => {
			if (!$connectedNodeIds.has(node.id)) return false;
			return primaryIds.has(node.id) || $connectedIds.has(node.id);
		});
	}
);

// Filtered edges - show edges where at least one endpoint is a primary match
export const filteredEdges = derived(
	[trafficFilteredEdges, filteredNodes, primaryMatchedNodes, debouncedFilterStore],
	([$trafficEdges, $nodes, $primaryNodes, $filters]) => {
		const nodeIds = new Set($nodes.map((n) => n.id));
		const primaryIds = new Set($primaryNodes.map((n) => n.id));

		return $trafficEdges.filter((link) => {
			// Both nodes must be visible
			if (!nodeIds.has(link.source) || !nodeIds.has(link.target)) return false;

			// If the view is narrowed, at least one endpoint must be a primary match
			if (viewIsNarrowed($filters.search, $filters.deviceScope)) {
				return primaryIds.has(link.source) || primaryIds.has(link.target);
			}

			return true;
		});
	}
);

// Network stats
// Use edge-based totalBytes to avoid double-counting (each byte appears on both
// the sending and receiving node, but only once on the edge connecting them)
export const networkStats = derived([filteredNodes, filteredEdges], ([$nodes, $edges]) => {
	const totalBytes = $edges.reduce((sum, e) => sum + e.totalBytes, 0);
	const totalConnections = $edges.length;
	const tailscaleNodes = $nodes.filter((n) => n.isTailscale).length;
	const externalNodes = $nodes.length - tailscaleNodes;

	return {
		totalNodes: $nodes.length,
		totalConnections,
		totalBytes,
		tailscaleNodes,
		externalNodes
	};
});

// Combined store for export
export const networkStore = {
	subscribe: derived(
		[devices, networkLogs, processedNetwork, filteredNodes, filteredEdges, networkStats],
		([$devices, $logs, $processed, $filteredNodes, $filteredEdges, $stats]) => ({
			devices: $devices,
			logs: $logs,
			nodes: $processed.nodes,
			links: $processed.links,
			filteredNodes: $filteredNodes,
			filteredEdges: $filteredEdges,
			stats: $stats
		})
	).subscribe
};

// Retry state
const MAX_RETRIES = 3;
export const retryCount = writable(0);
export const retryingIn = writable<number | null>(null); // seconds until next retry
let retryTimeout: ReturnType<typeof setTimeout> | null = null;
let retryTickInterval: ReturnType<typeof setInterval> | null = null;

function clearRetryState() {
	if (retryTimeout) {
		clearTimeout(retryTimeout);
		retryTimeout = null;
	}
	if (retryTickInterval) {
		clearInterval(retryTickInterval);
		retryTickInterval = null;
	}
	retryCount.set(0);
	retryingIn.set(null);
}

function scheduleRetry(attempt: number) {
	// Clear any existing tick interval from a previous retry
	if (retryTickInterval) {
		clearInterval(retryTickInterval);
	}

	const delaySec = Math.pow(2, attempt - 1); // 1s, 2s, 4s
	retryingIn.set(delaySec);

	// Countdown ticker
	let remaining = delaySec;
	retryTickInterval = setInterval(() => {
		remaining--;
		if (remaining > 0) {
			retryingIn.set(remaining);
		} else {
			if (retryTickInterval) {
				clearInterval(retryTickInterval);
				retryTickInterval = null;
			}
		}
	}, 1000);

	retryTimeout = setTimeout(() => {
		retryingIn.set(null);
		loadNetworkData(attempt);
	}, delaySec * 1000);
}

// AbortController for in-flight requests
let activeController: AbortController | null = null;
// Traffic types the latest load asked for; undefined before any load.
let requestedScope: TrafficTypeScope | undefined;
// The flows of the last finished load, so turning a type off can drop them.
interface LoadedFlows {
	flows: AggregatedFlow[];
	start: Date;
	end: Date;
	// The window the flows cover, wider than requested over hourly-only data.
	served: { start: Date; end: Date };
	shown: string;
	scope: TrafficTypeScope;
	// False once a newer load has started.
	settled: boolean;
	// Every type in the window, fetched when a search comes up empty.
	complete?: Promise<{ nodes: NetworkNode[]; links: NetworkLink[] }>;
}
let loadedFlows: LoadedFlows | null = null;

function scopeKey(scope: TrafficTypeScope): string {
	return scope ? scope.join(',') : '';
}

function publishFlows() {
	if (!loadedFlows) return;
	const scope = trafficTypeScope(get(filterStore).trafficTypes);
	loadedFlows.shown = scopeKey(scope);
	let flows = loadedFlows.flows;
	if (scope) {
		const active = flows.filter((flow) => scope.includes(flow.trafficType as TrafficType));
		// Keep hidden flows when nothing else is left: empty stores read as
		// a window with no data at all. The views filter them out.
		if (active.length > 0) flows = active;
	}
	const logs = convertAggregatedFlowsToNetworkLogs(flows, loadedFlows.served.start, loadedFlows.served.end);
	networkLogs.set(logs); // For graph visualization
	rawLogs.set(logs); // For LogViewer with full detail
}

export function clearNetworkData() {
	requestedScope = undefined;
	loadedFlows = null;
	if (activeController) {
		activeController.abort();
		activeController = null;
	}
	clearRetryState();
	devices.set([]);
	networkLogs.set([]);
	rawLogs.set([]);
	services.set({});
	records.set({});
	lastUpdated.set(null);
	networkLoaded.set(false);
	uiStore.setError(null);
}

// Load network data
export async function loadNetworkData(currentAttempt = 0) {
	// Cancel any in-flight request
	if (activeController) {
		activeController.abort();
	}
	activeController = new AbortController();
	const signal = activeController.signal;
	const scope = trafficTypeScope(get(filterStore).trafficTypes);
	requestedScope = scope;
	if (loadedFlows) loadedFlows.settled = false;

	uiStore.setLoading(true);
	uiStore.setError(null);

	try {
		if (get(dataSourceStore).followLatest) {
			await dataSourceStore.fetchDataRange(signal);
			if (signal.aborted) return;
		}
		const { start, end } = get(queryTimeWindow);
		if (start.getFullYear() < 1970 || end.getFullYear() < 1970 || start >= end) {
			uiStore.setLoading(false);
			uiStore.setError('No valid traffic data window is available yet.');
			return;
		}

		// Fetch devices and services (always from live API)
		let [devicesData, servicesData] = await Promise.all([
			tailscaleService.getDevices(signal),
			tailscaleService.getServicesRecords(signal)
		]);

		// Fetch flow data from the backend aggregate store for the selected window.
		// This avoids browser-scale raw log payloads and avoids direct Tailscale API polling
		// on every refresh once the backend poller/importer is running.
		let aggregatedData = await tailscaleService.getAggregatedFlows(start, end, scope ?? undefined, signal);
		if (scope && !aggregatedData.flows?.length && !signal.aborted) {
			// No traffic of the active types. Load the rest so a window that
			// holds only hidden types is not reported as having no data.
			aggregatedData = await tailscaleService.getAggregatedFlows(start, end, undefined, signal);
			if (!signal.aborted) requestedScope = null;
		}
		devicesData = mergeSyntheticDevices(devicesData, aggregatedData.flows || []);

		if (signal.aborted) return;

		devices.set(devicesData);
		const served = servedWindow(start, end, aggregatedData.metadata?.hourlyOnly);
		loadedFlows = { flows: aggregatedData.flows || [], start, end, served, shown: '', scope: requestedScope ?? null, settled: true };
		publishFlows();
		services.set(servicesData.services || {});
		records.set(servicesData.records || {});
		lastUpdated.set(new Date());
		clearRetryState();
	} catch (err) {
		if (signal.aborted) return; // Silently ignore cancelled requests
		console.error('Failed to load network data:', err);
		uiStore.setError(err instanceof Error ? err.message : 'Failed to load network data');

		const nextAttempt = currentAttempt + 1;
		retryCount.set(nextAttempt);
		if (nextAttempt < MAX_RETRIES) {
			scheduleRetry(nextAttempt);
		}
	} finally {
		if (!signal.aborted) {
			if (!get(uiStore).error) networkLoaded.set(true);
			uiStore.setLoading(false);
		}
	}
}

function mergeSyntheticDevices(existing: Device[], flows: AggregatedFlow[]): Device[] {
	const byID = new Map(existing.map((device) => [device.id, device]));

	for (const flow of flows) {
		addSyntheticDevice(byID, flow.srcNodeId, flow.srcDisplayName);
		addSyntheticDevice(byID, flow.dstNodeId, flow.dstDisplayName);
	}

	return Array.from(byID.values());
}

async function completeNetwork(loaded: LoadedFlows) {
	const missing = missingTypes(loaded.scope);
	const response = await tailscaleService.getAggregatedFlows(loaded.start, loaded.end, missing);
	loaded.flows = [...loaded.flows, ...(response.flows || [])];
	loaded.scope = null;
	const list = mergeSyntheticDevices(get(devices), loaded.flows);
	if (loadedFlows === loaded) {
		devices.set(list);
		if (loaded.shown !== scopeKey(trafficTypeScope(get(filterStore).trafficTypes))) publishFlows();
	}
	const logs = convertAggregatedFlowsToNetworkLogs(loaded.flows, loaded.served.start, loaded.served.end);
	return processNetworkLogs(logs, list, get(services), get(records));
}

// The empty graph offers switched-off types that hold a match. Those types
// were not loaded, so fetch them the first time that question comes up.
setHiddenTrafficFinder((filters) => {
	const loaded = loadedFlows;
	if (!loaded || (!loaded.scope && !loaded.complete)) return null;
	if (missingTypes(trafficTypeScope(filters.trafficTypes)).length === 0) return null;
	loaded.complete ??= completeNetwork(loaded).catch((err) => {
		loaded.complete = undefined;
		throw err;
	});
	return loaded.complete.then((network) => hiddenMatchTypes(network, filters));
});

function addSyntheticDevice(byID: Map<string, Device>, id: string, displayName?: string) {
	if (!id || byID.has(id)) return;
	const name = formatSyntheticDeviceName(id, displayName);
	byID.set(id, {
		id,
		name,
		hostname: isValidIPv4(name) || isIPv6(name) ? name : name.split('.')[0] || name,
		user: '',
		os: '',
		addresses: [],
		online: false,
		lastSeen: '',
		authorized: true,
		clientVersion: '',
		tags: [],
		isExternal: false
	});
}

function formatSyntheticDeviceName(id: string, displayName?: string): string {
	const raw = displayName || id;
	if (/^[A-Za-z0-9]{8,}CNTRL$/.test(raw)) {
		return `Unknown Tailscale node ${raw.slice(0, 4)}`;
	}
	return raw;
}

// Manual retry with reset backoff
export function retryLoadNetworkData() {
	clearRetryState();
	loadNetworkData(0);
}

// Centralized auto-refresh interval (5 minutes, the default poll cadence)
export const AUTO_REFRESH_INTERVAL = 300_000;

// Auto-refresh state. True only while the window is live and this page armed the timer.
export const isAutoRefreshing = writable(false);

const networkLive = createLiveRefresh(() => {
	void loadNetworkData(0);
}, (running) => isAutoRefreshing.set(running));

// Turning a type off drops it from what is loaded, so views that read the
// stores directly see the same traffic as the graph. Turning on a type that
// was not loaded fetches again. Other pages change the same filter, and the
// Traffic page loads on mount, so only a mounted Traffic page reloads here.
function scopeSatisfied(wanted: TrafficTypeScope): boolean {
	if (requestedScope === undefined || scopeCovers(requestedScope, wanted)) return true;
	return !!loadedFlows && loadedFlows.settled && scopeCovers(loadedFlows.scope, wanted);
}

filterStore.subscribe(($filters) => {
	if (requestedScope === undefined) return;
	const wanted = trafficTypeScope($filters.trafficTypes);
	if (loadedFlows && loadedFlows.shown !== scopeKey(wanted)) publishFlows();
	if (scopeSatisfied(wanted)) return;
	queueMicrotask(() => {
		if (requestedScope === undefined || !networkLive.isArmed()) return;
		if (scopeSatisfied(trafficTypeScope(get(filterStore).trafficTypes))) return;
		clearRetryState();
		void loadNetworkData(0);
	});
});

// Clean up on page unload to prevent memory leaks
if (typeof window !== 'undefined') {
	window.addEventListener('beforeunload', () => {
		stopAutoRefresh();
		clearRetryState();
	});
}

export function startAutoRefresh(intervalMs = AUTO_REFRESH_INTERVAL) {
	networkLive.start(intervalMs);
}

export function stopAutoRefresh() {
	networkLive.stop();
}

// Pin the current window, or return to a live window of the same length.
// Kept so existing callers still pause and resume from the time window.
export function toggleAutoRefresh() {
	const state = get(dataSourceStore);
	if (state.followLatest) {
		if (state.selectedStart && state.selectedEnd) {
			dataSourceStore.setSelectedRange(state.selectedStart, state.selectedEnd);
		}
		return;
	}
	dataSourceStore.showLatestWindow(state.dataRange, state.latestWindowMs);
	void loadNetworkData(0);
}
