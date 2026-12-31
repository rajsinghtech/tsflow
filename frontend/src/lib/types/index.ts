// Device types from Tailscale API
export interface Device {
	id: string;
	name: string;
	hostname: string;
	addresses: string[];
	os: string;
	clientVersion: string;
	lastSeen: string;
	online: boolean;
	tags?: string[];
	user: string;
	authorized: boolean;
	isExternal: boolean;
}

// Network traffic types
export type TrafficType = 'virtual' | 'subnet' | 'physical' | 'exit';
export type Protocol = 'tcp' | 'udp' | 'icmp' | 'other';

export interface TrafficEntry {
	proto: number;
	src: string;
	dst: string;
	txPkts: number;
	txBytes: number;
	rxPkts?: number;
	rxBytes?: number;
	// Aggregated historical flows may carry destination port totals directly
	// because they no longer contain one raw event per port.
	ports?: PortStat[];
	// Directional aggregate metadata is present only for aggregate flows whose
	// protocol and destination-port observations were preserved by direction.
	directional?: DirectionalTrafficMetadata;
	// Set on the reverse row an aggregated pair adds for the graph when the
	// forward row already carries both directions. The log table skips it.
	mirror?: boolean;
	// Ports seen only in the reverse direction of a pair whose mirror row the
	// log table skips. Search reads them; the graph does not.
	peerPorts?: PortStat[];
}

export interface DirectionalTrafficMetadata {
	protocolBytes?: Record<string, number>;
	ports?: PortStat[];
}

export interface NetworkLog {
	logged: string;
	nodeId: string;
	start: string;
	end: string;
	virtualTraffic: TrafficEntry[];
	exitTraffic?: TrafficEntry[];
	subnetTraffic: TrafficEntry[];
	physicalTraffic: TrafficEntry[];
}

export interface NetworkLogsResponse {
	logs: NetworkLog[];
}

// Graph node/edge types
export interface NetworkNode {
	id: string;
	ip: string;
	displayName: string;
	nodeType: 'ip';
	totalBytes: number;
	txBytes: number;
	rxBytes: number;
	connections: number;
	tags: string[];
	user?: string;
	isTailscale: boolean;
	ips: string[];
	incomingPorts: Set<number>;
	outgoingPorts: Set<number>;
	protocols: Set<string>;
	device?: Device;
	isVIPService: boolean;
}

export interface NetworkLink {
	id: string;
	source: string;
	target: string;
	originalSource: string;
	originalTarget: string;
	totalBytes: number;
	txBytes: number;
	rxBytes: number;
	packets: number;
	protocol: Protocol;
	trafficType: TrafficType;
	ports: Set<number>;
	// Historical aggregate flows may retain separate observations for each
	// direction. Legacy/live entries leave this unset and use the fields above.
	directions?: NetworkLinkDirection[];
}

export interface NetworkLinkDirection {
	source: string;
	target: string;
	protocol: Protocol;
	ports: Set<number>;
	// IANA number, kept only when protocol is 'other' and the number is known.
	protoNumber?: number;
}

// DeviceScope is the optional "My devices" view. Null means the
// traffic graph is not narrowed. An empty list matches no devices.
export interface DeviceScope {
	owners: string[];
	tags: string[];
}

// Filter types
export interface FilterState {
	search: string;
	protocols: Protocol[];
	trafficTypes: TrafficType[];
	minBandwidth: number;
	maxBandwidth: number;
	minConnections: number;
	showIpv4: boolean;
	showIpv6: boolean;
	selectedTags: string[];
	deviceScope: DeviceScope | null;
}

// UI state types
export interface UIState {
	showFilterPanel: boolean;
	showLogViewer: boolean;
	mobileDrawerOpen: boolean;
	selectedNodeId: string | null;
	selectedEdgeId: string | null;
	isLoading: boolean;
	error: string | null;
}

// Stats types
export interface PortStat {
	port: number;
	proto: number;
	bytes: number;
}

export interface TrafficStatsBucket {
	bucket: number;
	tcpBytes: number;
	udpBytes: number;
	otherProtoBytes: number;
	virtualBytes: number;
	exitBytes: number;
	subnetBytes: number;
	physicalBytes: number;
	totalFlows: number;
	uniquePairs: number;
	topPorts: string;
}

export interface TrafficStatsSummary {
	tcpBytes: number;
	udpBytes: number;
	otherProtoBytes: number;
	virtualBytes: number;
	exitBytes: number;
	subnetBytes: number;
	physicalBytes: number;
	totalFlows: number;
	uniquePairs: number;
	// Distinct nodes with traffic in the window. Absent on older responses.
	totalNodes?: number;
}

export interface TopPair {
	srcNodeId: string;
	srcDisplayName?: string;
	srcOwner?: string;
	dstNodeId: string;
	dstDisplayName?: string;
	dstOwner?: string;
	txBytes: number;
	rxBytes: number;
	totalBytes: number;
	flowCount: number;
}

export interface NodeDetailStats {
	nodeId: string;
	totalTx: number;
	totalRx: number;
	tcpBytes: number;
	udpBytes: number;
	otherBytes: number;
	topPeers: TopPair[];
	topPorts: PortStat[];
}
