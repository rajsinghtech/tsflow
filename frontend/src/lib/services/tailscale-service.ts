import type { RankedPair, RankedTalker, RankMetadata, RankQueryParams } from '#lib/analytics/rank-query';
import { rankQueryPath } from '#lib/analytics/rank-query';
import type { HourlyOnly } from '#lib/utils/hourly-only';
import { api } from './api-service';
import type { Device, NetworkLogsResponse, PortStat, TrafficStatsBucket, TrafficStatsSummary, NodeDetailStats } from '#lib/types';

export interface DevicesResponse {
	devices: Device[];
}

export interface ServicesResponse {
	services: Record<string, { name: string; addrs: string[] }>;
	records: Record<string, { addrs: string[]; comment?: string }>;
}

export interface DataRange {
	earliest: string;
	latest: string;
	count: number;
	// Set with tiered retention: only hourly totals exist before this.
	hourlyUntil?: string;
}

export interface AggregatedFlow {
	// Node pair aggregates (device IDs or IPs for external nodes)
	srcNodeId: string;
	dstNodeId: string;
	srcDisplayName?: string;
	dstDisplayName?: string;
	trafficType: string;
	totalTxBytes: number;
	totalRxBytes: number;
	totalTxPkts: number;
	totalRxPkts: number;
	flowCount: number;
	ports?: PortStat[];
	// Directional aggregate metadata. These fields are omitted by older
	// backends/legacy rows and must not be inferred from the union ports field.
	directional?: boolean;
	txProtocolBytes?: Record<string, number>;
	rxProtocolBytes?: Record<string, number>;
	txPorts?: PortStat[];
	rxPorts?: PortStat[];
	// Legacy fields for backwards compatibility
	nodeId?: string;
	protocol?: number;
	srcIp?: string;
	srcPort?: number;
	dstIp?: string;
	dstPort?: number;
	firstSeen?: string;
	lastSeen?: string;
}

export interface AggregatedFlowsResponse {
	flows: AggregatedFlow[];
	// Present only when a graph view was asked for and the server sent one.
	graph?: ServerGraph;
	metadata: {
		count: number;
		start: string;
		end: string;
		source: string;
		totalCount?: number;
		truncated?: boolean;
		hourlyOnly?: HourlyOnly;
	};
}

export interface ServerGraphDevice {
	id: string;
	endpoints?: string[];
	name?: string;
	txBytes: number;
	rxBytes: number;
	connections: number;
	ports?: number[];
	group?: string;
	types?: string[];
}

export interface ServerGraphGroup {
	id: string;
	kind: 'tag' | 'user' | 'subnet';
	label: string;
	memberCount: number;
	totalBytes: number;
	connections: number;
	expanded?: boolean;
}

export interface ServerGraphEdge {
	source: string;
	target: string;
	trafficType: string;
	txBytes: number;
	rxBytes: number;
}

export interface ServerGraph {
	mode: 'grouped' | 'full' | 'nodes' | 'types' | 'detail';
	snapshot: string;
	digest?: string;
	groups?: ServerGraphGroup[];
	devices: ServerGraphDevice[];
	edges?: ServerGraphEdge[];
	collapsedEdges?: ServerGraphEdge[];
	flowDevices?: ServerGraphDevice[];
	stats?: { totalNodes: number; totalConnections: number; totalBytes: number; tailscaleNodes: number; externalNodes: number };
	peak?: ServerGraphDevice;
	names?: { services: Record<string, { name: string; addrs: string[]; tags?: string[] }>; records: ServicesResponse['records'] };
}

export interface GraphQuery {
	mode: 'auto' | 'nodes' | 'types' | 'detail';
	snapshot?: string;
	expand?: string[];
	boundary?: string;
	openMatched?: boolean;
	match?: { digest: string; bits: string };
	ports?: string;
	node?: string;
	peer?: string;
}

function graphQueryString(q: GraphQuery): string {
	const params = new URLSearchParams({ graph: q.mode });
	if (q.snapshot) params.set('snapshot', q.snapshot);
	for (const id of q.expand ?? []) params.append('expand', id);
	if (q.boundary) params.set('boundary', q.boundary);
	if (q.openMatched) params.set('openMatched', '1');
	if (q.match) {
		params.set('digest', q.match.digest);
		params.set('match', q.match.bits);
	}
	if (q.ports) params.set('ports', q.ports);
	if (q.node) params.set('node', q.node);
	if (q.peer) params.set('peer', q.peer);
	return `&${params.toString()}`;
}

export interface PollerStatus {
	running: boolean;
	lastPollTime: string;
	lastPollCount: number;
	totalPolled: number;
	pollErrors: number;
	pollInterval: string;
	// Set while the most recent poll failed; a good poll clears it.
	lastError?: string;
	lastErrorTime?: string;
	// Set while flow logs wait to be ingested, for example during a backlog.
	cursor?: string;
	pendingObjects?: number;
	unfilled?: { start: string; end: string };
	database?: {
		tableCounts?: {
			flow_logs_current?: number;
			node_pairs_minutely?: number;
			node_pairs_hourly?: number;
			node_pairs_daily?: number;
			bandwidth_minutely?: number;
			bandwidth_hourly?: number;
			bandwidth_daily?: number;
			bandwidth_by_node_minutely?: number;
			bandwidth_by_node_hourly?: number;
			bandwidth_by_node_daily?: number;
		};
		dbSizeBytes: number;
		dataRange: DataRange;
	};
}

export interface BandwidthBucket {
	time: string;
	txBytes: number;
	rxBytes: number;
	// Seconds of this bucket that fall inside the query window. Partial edge
	// buckets are shorter than metadata.bucketSeconds.
	seconds?: number;
}

export interface BandwidthResponse {
	buckets: BandwidthBucket[];
	metadata: {
		count: number;
		start: string;
		end: string;
		bucketSeconds: number;
		hourlyOnly?: HourlyOnly;
	};
}

export const tailscaleService = {
	async getDevices(signal?: AbortSignal): Promise<Device[]> {
		const response = await api.get<DevicesResponse>('/devices', { signal });
		// Older backends sent null for a device with no addresses.
		return (response.devices || []).map((device) => (device.addresses ? device : { ...device, addresses: [] }));
	},

	async getNetworkLogs(start: Date, end: Date, signal?: AbortSignal): Promise<NetworkLogsResponse> {
		const startISO = start.toISOString();
		const endISO = end.toISOString();
		return api.get<NetworkLogsResponse>(`/network-logs?start=${startISO}&end=${endISO}`, { signal });
	},

	async getServicesRecords(signal?: AbortSignal): Promise<ServicesResponse> {
		return api.get<ServicesResponse>('/services-records', { signal });
	},

	async getAggregatedFlows(start: Date, end: Date, trafficTypes?: string[], signal?: AbortSignal, graph?: GraphQuery): Promise<AggregatedFlowsResponse> {
		const startISO = start.toISOString();
		const endISO = end.toISOString();
		let url = `/flow-logs/aggregated?start=${startISO}&end=${endISO}`;
		if (trafficTypes && trafficTypes.length > 0) {
			url += `&trafficTypes=${trafficTypes.join(',')}`;
		}
		if (graph) url += graphQueryString(graph);
		return api.get<AggregatedFlowsResponse>(url, { signal });
	},

	async getDataRange(signal?: AbortSignal): Promise<DataRange> {
		return api.get<DataRange>('/flow-logs/range', { signal });
	},

	async getPollerStatus(): Promise<PollerStatus> {
		return api.get<PollerStatus>('/poller/status');
	},

	async getBandwidth(
		start: Date,
		end: Date,
		ipsOrNodeId?: string[] | string,
		signal?: AbortSignal,
		trafficTypes?: string[]
	): Promise<BandwidthResponse> {
		const startISO = start.toISOString();
		const endISO = end.toISOString();
		let url = `/bandwidth?start=${startISO}&end=${endISO}`;
		if (ipsOrNodeId) {
			if (Array.isArray(ipsOrNodeId)) {
				// Backwards compatible: pass IPs to resolve to node IDs
				url += `&ips=${ipsOrNodeId.join(',')}`;
			} else {
				// New: pass node ID directly
				url += `&nodeId=${encodeURIComponent(ipsOrNodeId)}`;
			}
		}
		if (trafficTypes && trafficTypes.length > 0) {
			url += `&trafficTypes=${trafficTypes.map(encodeURIComponent).join(',')}`;
		}
		return api.get<BandwidthResponse>(url, { signal });
	},

	async getStatsOverview(start: Date, end: Date, signal?: AbortSignal, trafficTypes?: string[]): Promise<{
		summary: TrafficStatsSummary;
		buckets: TrafficStatsBucket[];
		metadata: { start: string; end: string; bucketCount: number; source: string; trafficTypes?: string[] };
	}> {
		const startISO = start.toISOString();
		const endISO = end.toISOString();
		let url = `/stats/overview?start=${startISO}&end=${endISO}`;
		if (trafficTypes && trafficTypes.length > 0) {
			url += `&trafficTypes=${trafficTypes.map(encodeURIComponent).join(',')}`;
		}
		return api.get(url, { signal });
	},

	async getDeviceTimeline(
		nodeId: string,
		start: Date,
		end: Date,
		options?: { limit?: number; offset?: number; trafficTypes?: string[]; me?: boolean; signal?: AbortSignal }
	): Promise<{
		nodeId: string;
		hostname: string;
		bucketSeconds: number;
		buckets: Array<{
			time: string;
			seconds?: number;
			virtual: { txBytes: number; rxBytes: number };
			subnet: { txBytes: number; rxBytes: number };
			exit: { txBytes: number; rxBytes: number };
			physical?: { txBytes: number; rxBytes: number };
		}>;
		peers: Array<{
			peerId: string;
			hostname: string;
			txBytes: number;
			rxBytes: number;
			totalBytes: number;
			flowCount: number;
		}>;
		metadata: { count: number; hasMore: boolean; limit: number; offset: number; bucketSeconds: number };
	}> {
		const params = new URLSearchParams({
			node: nodeId,
			start: start.toISOString(),
			end: end.toISOString(),
			limit: String(options?.limit ?? 8),
			offset: String(options?.offset ?? 0)
		});
		if (options?.trafficTypes && options.trafficTypes.length > 0) {
			params.set('trafficTypes', options.trafficTypes.join(','));
		}
		if (options?.me) params.set('me', '1');
		return api.get(`/analytics/device-timeline?${params.toString()}`, { signal: options?.signal });
	},

	async getViewerSummary(
		start: Date,
		end: Date,
		options?: { lookback?: string; trafficTypes?: string[]; signal?: AbortSignal }
	): Promise<{
		login: string;
		devices: Array<{
			nodeId: string;
			hostname: string;
			owner: string;
			online: boolean;
			tags?: string[];
			txBytes: number;
			rxBytes: number;
			totalBytes: number;
			flowCount: number;
		}>;
		traffic: { txBytes: number; rxBytes: number; totalBytes: number; flowCount: number };
		timelines: Array<{
			nodeId: string;
			hostname: string;
			buckets: Array<{
				time: string;
				seconds?: number;
				virtual: { txBytes: number; rxBytes: number };
				subnet: { txBytes: number; rxBytes: number };
				exit: { txBytes: number; rxBytes: number };
				physical?: { txBytes: number; rxBytes: number };
			}>;
			peers: Array<{ peerId: string; hostname: string; totalBytes: number; flowCount: number }>;
		}>;
		peers: Array<{ peerId: string; hostname: string; totalBytes: number; flowCount: number }>;
		newPairs: Array<{
			srcNodeId: string;
			srcHostname: string;
			dstNodeId: string;
			dstHostname: string;
			totalBytes: number;
			flowCount: number;
			firstSeen: string;
		}>;
		metadata?: {
			start: string;
			end: string;
			lookback: string;
			lookbackStart?: string;
			dataStart?: string | null;
			lookbackComplete?: boolean;
		};
	}> {
		const params = new URLSearchParams({
			start: start.toISOString(),
			end: end.toISOString()
		});
		if (options?.lookback) params.set('lookback', options.lookback);
		if (options?.trafficTypes && options.trafficTypes.length > 0) {
			params.set('trafficTypes', options.trafficTypes.join(','));
		}
		return api.get(`/analytics/me?${params.toString()}`, { signal: options?.signal });
	},

	async getNodeStats(nodeId: string, start: Date, end: Date): Promise<NodeDetailStats> {
		const startISO = start.toISOString();
		const endISO = end.toISOString();
		return api.get(`/stats/node/${encodeURIComponent(nodeId)}?start=${startISO}&end=${endISO}`);
	},

	async getRankedTalkers(
		query: RankQueryParams,
		signal?: AbortSignal
	): Promise<{ talkers: RankedTalker[] | null; metadata: RankMetadata }> {
		return api.get(rankQueryPath('talkers', query), { signal });
	},

	async getRankedPairs(
		query: RankQueryParams,
		signal?: AbortSignal
	): Promise<{ pairs: RankedPair[] | null; metadata: RankMetadata }> {
		return api.get(rankQueryPath('pairs', query), { signal });
	}
};
