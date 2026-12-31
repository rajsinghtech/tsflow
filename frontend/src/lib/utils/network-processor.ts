import type { Device, NetworkLog, NetworkNode, NetworkLink, TrafficType } from '#lib/types';
import { extractIP, extractPort, categorizeIP, ipMatches, normalizeIPv6 } from './ip-utils';
import { getProtocolName } from './protocol';

interface VIPServiceInfo {
	name: string;
	addrs: string[];
	tags?: string[];
}

interface StaticRecordInfo {
	addrs: string[];
	comment?: string;
}

interface ProcessedNetwork {
	nodes: NetworkNode[];
	links: NetworkLink[];
}

// Check if a string looks like an IP address (vs a device ID)
function isIPAddress(value: string): boolean {
	//Guard against null values
	if (!value) return false;
	// IPv4: contains dots and numbers
	if (/^\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}(:\d+)?$/.test(value)) return true;
	// IPv6: contains colons but starts with [ or has many colons
	if (value.startsWith('[') || (value.match(/:/g) || []).length > 1) return true;
	// Tailscale 100.x.x.x format
	if (value.startsWith('100.')) return true;
	return false;
}

function isOpaqueTailscaleNodeID(value: string): boolean {
	return /^[A-Za-z0-9]{8,}CNTRL$/.test(value);
}

function formatUnknownNodeID(value: string): string {
	if (isOpaqueTailscaleNodeID(value)) {
		return `Unknown Tailscale node ${value.slice(0, 4)}`;
	}
	return value;
}

function displayAddress(value: string): string {
	return isIPAddress(value) ? value : '';
}

// DeviceLookup resolves a device id or address. byIP must agree with ipMatches,
// and the first device in the input list wins when ids or addresses collide.
export interface DeviceLookup {
	byId(id: string): Device | undefined;
	byIP(ip: string): Device | undefined;
}

function addressKey(addr: string): string {
	if (addr.includes(':')) return normalizeIPv6(addr);
	return addr;
}

export function linearDeviceLookup(devices: Device[]): DeviceLookup {
	return {
		byId(id) {
			return devices.find((device) => device.id === id);
		},
		byIP(ip) {
			return devices.find((device) => device.addresses.some((addr) => ipMatches(ip, addr)));
		}
	};
}

export function indexedDeviceLookup(devices: Device[]): DeviceLookup {
	const byId = new Map<string, Device>();
	const byIP = new Map<string, Device>();
	for (const device of devices) {
		if (!byId.has(device.id)) byId.set(device.id, device);
		for (const addr of device.addresses) {
			const key = addressKey(addr);
			if (!byIP.has(key)) byIP.set(key, device);
		}
	}
	return {
		byId(id) {
			return byId.get(id);
		},
		byIP(ip) {
			return byIP.get(addressKey(ip));
		}
	};
}

// Get device name from IP or device ID
function getDeviceName(
	ipOrId: string,
	devices: DeviceLookup,
	services: Record<string, VIPServiceInfo> = {},
	records: Record<string, StaticRecordInfo> = {}
): string {
	// If it's a device ID, look up directly
	if (!isIPAddress(ipOrId)) {
		const device = devices.byId(ipOrId);
		if (device) {
			const shortName = device.name.split('.')[0];
			const name = shortName || device.name;
			return formatUnknownNodeID(name);
		}
		return formatUnknownNodeID(ipOrId);
	}

	// Extract IP from IP:port format
	const ip = extractIP(ipOrId);

	// Check regular devices by IP
	const device = devices.byIP(ip);
	if (device) {
		const shortName = device.name.split('.')[0];
		return shortName || device.name;
	}

	// Check VIP services
	for (const [serviceName, serviceInfo] of Object.entries(services)) {
		if (serviceInfo.addrs?.some((addr) => ipMatches(ip, addr))) {
			const cleanName = serviceName.startsWith('svc:') ? serviceName.substring(4) : serviceName;
			return cleanName;
		}
	}

	// Check static records
	for (const [recordName, recordInfo] of Object.entries(records)) {
		if (recordInfo.addrs?.some((addr) => ipMatches(ip, addr))) {
			return recordName;
		}
	}

	return ip;
}

// Get device data from IP or device ID
function getDeviceData(ipOrId: string, devices: DeviceLookup): Device | null {
	// If it's a device ID, look up directly
	if (!isIPAddress(ipOrId)) {
		return devices.byId(ipOrId) || null;
	}
	// Otherwise look up by IP
	const ip = extractIP(ipOrId);
	return devices.byIP(ip) || null;
}

// Get service data from IP
function getServiceData(
	ipOrId: string,
	services: Record<string, VIPServiceInfo> = {}
): VIPServiceInfo | null {
	const ip = extractIP(ipOrId);
	for (const serviceInfo of Object.values(services)) {
		if (serviceInfo.addrs?.some((addr) => ipMatches(ip, addr))) {
			return serviceInfo;
		}
	}
	return null;
}

// Get the IP from either IP:port format or device ID
function resolveToIP(ipOrId: string, devices: DeviceLookup): string {
	// If it's already an IP, extract it
	if (isIPAddress(ipOrId)) {
		return extractIP(ipOrId);
	}
	// If it's a device ID, get the first IP from the device
	const device = devices.byId(ipOrId);
	if (device && device.addresses.length > 0) {
		return device.addresses[0];
	}
	// Return the ID as-is (for external nodes)
	return ipOrId;
}

// Resolve a flow endpoint to a stable graph identity. Display names are
// presentation data and are not unique (two devices may share a hostname),
// so they must never be used as node IDs.
function resolveToNodeID(
	ipOrId: string,
	devices: DeviceLookup,
	services: Record<string, VIPServiceInfo> = {},
	records: Record<string, StaticRecordInfo> = {}
): string {
	if (!isIPAddress(ipOrId)) {
		return devices.byId(ipOrId)?.id || ipOrId;
	}

	const ip = extractIP(ipOrId);
	const device = devices.byIP(ip);
	if (device) return device.id;

	for (const [serviceName, serviceInfo] of Object.entries(services)) {
		if (serviceInfo.addrs?.some((addr) => ipMatches(ip, addr))) {
			return serviceName.startsWith('svc:') ? serviceName : `svc:${serviceName}`;
		}
	}
	for (const [recordName, recordInfo] of Object.entries(records)) {
		if (recordInfo.addrs?.some((addr) => ipMatches(ip, addr))) {
			return `record:${recordName}`;
		}
	}

	return ip;
}

function addDirectionalObservation(
	link: NetworkLink,
	source: string,
	target: string,
	protocolNumber: number,
	ports: Set<number>
) {
	if (!link.directions) link.directions = [];
	const protocol = getProtocolName(protocolNumber);
	const protoNumber = protocol === 'other' && protocolNumber > 0 ? protocolNumber : undefined;

	const existing = link.directions.find(
		(direction) =>
			direction.source === source &&
			direction.target === target &&
			direction.protocol === protocol &&
			direction.protoNumber === protoNumber
	);
	if (existing) {
		for (const port of ports) existing.ports.add(port);
		return;
	}

	link.directions.push({ source, target, protocol, ports: new Set(ports), ...(protoNumber ? { protoNumber } : {}) });
}

function addDirectionalTraffic(link: NetworkLink, traffic: NetworkLog['virtualTraffic'][number], source: string, target: string) {
	const protocolNumbers = new Set<number>();
	for (const rawProtocol of Object.keys(traffic.directional?.protocolBytes || {})) {
		const protocol = Number(rawProtocol);
		if (Number.isInteger(protocol) && protocol >= 0) protocolNumbers.add(protocol);
	}
	for (const port of traffic.directional?.ports || []) {
		if (Number.isInteger(port.proto) && port.proto >= 0) protocolNumbers.add(port.proto);
	}
	if (protocolNumbers.size === 0) protocolNumbers.add(traffic.proto || 0);

	for (const protocolNumber of protocolNumbers) {
		const ports = new Set<number>();
		for (const port of traffic.directional?.ports || []) {
			if (port.port > 0 && port.proto === protocolNumber) ports.add(port.port);
		}
		addDirectionalObservation(link, source, target, protocolNumber, ports);
	}
}

// Process network logs to create nodes and links
export function processNetworkLogs(
	logs: NetworkLog[],
	devices: Device[],
	services: Record<string, VIPServiceInfo> = {},
	records: Record<string, StaticRecordInfo> = {}
): ProcessedNetwork {
	return processNetworkLogsWithLookup(logs, indexedDeviceLookup(devices), services, records);
}

export function processNetworkLogsWithLookup(
	logs: NetworkLog[],
	devices: DeviceLookup,
	services: Record<string, VIPServiceInfo> = {},
	records: Record<string, StaticRecordInfo> = {}
): ProcessedNetwork {
	if (!logs || logs.length === 0) {
		return { nodes: [], links: [] };
	}

	const nodeMap = new Map<string, NetworkNode>();
	const linkMap = new Map<string, NetworkLink>();

	logs.forEach((log) => {
		const allTraffic = [
			...(log.virtualTraffic || []).map((t) => ({ ...t, type: 'virtual' as TrafficType })),
			...(log.exitTraffic || []).map((t) => ({ ...t, type: 'exit' as TrafficType })),
			...(log.subnetTraffic || []).map((t) => ({ ...t, type: 'subnet' as TrafficType })),
			...(log.physicalTraffic || []).map((t) => ({
				...t,
				type: 'physical' as TrafficType,
				proto: t.proto || 0
			}))
		];

		allTraffic.forEach((traffic) => {
			// Skip entries with missing src or dst (e.g. some exitTraffic entries
			// from the Tailscale API omit the src field)
			if (!traffic.src || !traffic.dst) return;

			// Handle both IP:port format (live) and device ID format (historical)
			const srcIP = resolveToIP(traffic.src, devices);
			const dstIP = resolveToIP(traffic.dst, devices);

			// Create or update source node
			const srcDeviceName = getDeviceName(traffic.src, devices, services, records);
			const srcNodeId = resolveToNodeID(traffic.src, devices, services, records);

			if (!nodeMap.has(srcNodeId)) {
				const srcAddress = displayAddress(srcIP);
				const deviceData = getDeviceData(traffic.src, devices);
				const serviceData = getServiceData(traffic.src, services);
				const isTailscale = !!deviceData || (srcAddress ? categorizeIP(srcAddress).includes('tailscale') : false);
				const ipTags = srcAddress ? categorizeIP(srcAddress) : (isOpaqueTailscaleNodeID(traffic.src) ? ['unresolved'] : []);
				const deviceTags = deviceData?.tags || [];
				const serviceTags = serviceData?.tags || [];
				const allTags = [...new Set([...ipTags, ...deviceTags, ...serviceTags])];

				nodeMap.set(srcNodeId, {
					id: srcNodeId,
					ip: srcAddress,
					displayName: srcDeviceName,
					nodeType: 'ip',
					totalBytes: 0,
					txBytes: 0,
					rxBytes: 0,
					connections: 0,
					tags: allTags,
					user: deviceData?.user,
					isTailscale,
					ips: srcAddress ? [srcAddress] : [],
					incomingPorts: new Set<number>(),
					outgoingPorts: new Set<number>(),
					protocols: new Set<string>(),
					device: deviceData || undefined,
					isVIPService: serviceData !== null
				});
			} else {
				const existingNode = nodeMap.get(srcNodeId)!;
				const srcAddress = displayAddress(srcIP);
				if (srcAddress && !existingNode.ips.includes(srcAddress)) {
					existingNode.ips.push(srcAddress);
					const newTags = categorizeIP(srcAddress);
					const deviceData = getDeviceData(traffic.src, devices);
					const serviceData = getServiceData(traffic.src, services);
					const deviceTags = deviceData?.tags || [];
					const serviceTags = serviceData?.tags || [];
					[...newTags, ...deviceTags, ...serviceTags].forEach((tag) => {
						if (!existingNode.tags.includes(tag)) {
							existingNode.tags.push(tag);
						}
					});
					if (!existingNode.user && deviceData?.user) {
						existingNode.user = deviceData.user;
					}
				}
			}

			// Create or update destination node
			const dstDeviceName = getDeviceName(traffic.dst, devices, services, records);
			const dstNodeId = resolveToNodeID(traffic.dst, devices, services, records);

			if (!nodeMap.has(dstNodeId)) {
				const dstAddress = displayAddress(dstIP);
				const deviceData = getDeviceData(traffic.dst, devices);
				const serviceData = getServiceData(traffic.dst, services);
				const isTailscale = !!deviceData || (dstAddress ? categorizeIP(dstAddress).includes('tailscale') : false);
				const ipTags = dstAddress ? categorizeIP(dstAddress) : (isOpaqueTailscaleNodeID(traffic.dst) ? ['unresolved'] : []);
				const deviceTags = deviceData?.tags || [];
				const serviceTags = serviceData?.tags || [];
				const allTags = [...new Set([...ipTags, ...deviceTags, ...serviceTags])];

				nodeMap.set(dstNodeId, {
					id: dstNodeId,
					ip: dstAddress,
					displayName: dstDeviceName,
					nodeType: 'ip',
					totalBytes: 0,
					txBytes: 0,
					rxBytes: 0,
					connections: 0,
					tags: allTags,
					user: deviceData?.user,
					isTailscale,
					ips: dstAddress ? [dstAddress] : [],
					incomingPorts: new Set<number>(),
					outgoingPorts: new Set<number>(),
					protocols: new Set<string>(),
					device: deviceData || undefined,
					isVIPService: serviceData !== null
				});
			} else {
				const existingNode = nodeMap.get(dstNodeId)!;
				const dstAddress = displayAddress(dstIP);
				if (dstAddress && !existingNode.ips.includes(dstAddress)) {
					existingNode.ips.push(dstAddress);
					const newTags = categorizeIP(dstAddress);
					const deviceData = getDeviceData(traffic.dst, devices);
					const serviceData = getServiceData(traffic.dst, services);
					const deviceTags = deviceData?.tags || [];
					const serviceTags = serviceData?.tags || [];
					[...newTags, ...deviceTags, ...serviceTags].forEach((tag) => {
						if (!existingNode.tags.includes(tag)) {
							existingNode.tags.push(tag);
						}
					});
					if (!existingNode.user && deviceData?.user) {
						existingNode.user = deviceData.user;
					}
				}
			}

			// Update node traffic volumes using TX-only approach.
			// Only use txBytes to avoid double-counting when both endpoints report the
			// same connection. Each byte is counted once as the sender's TX.
			// rxBytes mirrors the peer's txBytes and would duplicate if both report.
			const srcNode = nodeMap.get(srcNodeId)!;
			const dstNode = nodeMap.get(dstNodeId)!;

			// txBytes always represents what the src sent to dst. A self-flow has
			// one graph node, so do not also add the same bytes as RX.
			if (srcNodeId === dstNodeId) {
				srcNode.txBytes += traffic.txBytes || 0;
				srcNode.totalBytes = srcNode.txBytes + srcNode.rxBytes;
			} else {
				srcNode.txBytes += traffic.txBytes || 0;
				dstNode.rxBytes += traffic.txBytes || 0;
				srcNode.totalBytes = srcNode.txBytes + srcNode.rxBytes;
				dstNode.totalBytes = dstNode.txBytes + dstNode.rxBytes;
			}

			// Track port and protocol information
			const protocolName = getProtocolName(traffic.proto || 0);
			srcNode.protocols.add(protocolName);
			dstNode.protocols.add(protocolName);

			// Only track ports for virtual and subnet traffic (not physical)
			// Physical traffic represents underlying transport (DERP, direct) with different port semantics
			if (traffic.type !== 'physical' && (traffic.proto === 6 || traffic.proto === 17)) {
				const srcPort = extractPort(traffic.src);
				const dstPort = extractPort(traffic.dst);

				// Track ports with correct direction semantics:
				// - Source node: outgoing port (ephemeral, less meaningful)
				// - Destination node: incoming port (service port, meaningful for analysis)
				if (srcPort !== null) {
					srcNode.outgoingPorts.add(srcPort);
				}
				if (dstPort !== null) {
					dstNode.incomingPorts.add(dstPort);
				}
			}
			for (const port of traffic.ports || []) {
				if (port.port > 0) dstNode.incomingPorts.add(port.port);
			}

			// Create or update link - use bidirectional key to combine A->B and B->A
			const sortedIds = [srcNodeId, dstNodeId].sort();
			const linkKey = `${sortedIds[0]}<->${sortedIds[1]}|${traffic.type}`;

			if (!linkMap.has(linkKey)) {
				linkMap.set(linkKey, {
					id: linkKey,
					source: sortedIds[0],
					target: sortedIds[1],
					originalSource: srcIP,
					originalTarget: dstIP,
					totalBytes: 0,
					txBytes: 0,
					rxBytes: 0,
					packets: 0,
					protocol: protocolName,
					trafficType: traffic.type,
					ports: new Set<number>()
				});
			}

			// TX-only link accounting: attribute txBytes based on direction relative
			// to the sorted link key. This avoids double-counting when both endpoints report.
			const link = linkMap.get(linkKey)!;
			for (const port of traffic.ports || []) {
				if (port.port > 0) link.ports.add(port.port);
			}
			if (traffic.directional) {
				addDirectionalTraffic(link, traffic, srcNodeId, dstNodeId);
			}
			const isSrcFirst = srcNodeId === sortedIds[0];
			if (isSrcFirst) {
				link.txBytes += traffic.txBytes || 0;
			} else {
				link.rxBytes += traffic.txBytes || 0;
			}
			link.totalBytes = link.txBytes + link.rxBytes;
			link.packets += traffic.txPkts || 0;
		});
	});

	// Update connection counts
	linkMap.forEach((link) => {
		const srcNode = nodeMap.get(link.source);
		const dstNode = nodeMap.get(link.target);
		if (srcNode) srcNode.connections++;
		if (dstNode && dstNode.id !== srcNode?.id) dstNode.connections++;
	});

	return {
		nodes: Array.from(nodeMap.values()),
		links: Array.from(linkMap.values())
	};
}
