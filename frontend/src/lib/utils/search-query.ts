// Structured forms of the traffic search box: port: and CIDR.

function parsePort(text: string): number | null {
	if (!/^\d{1,5}$/.test(text)) return null;
	const port = Number(text);
	return port >= 1 && port <= 65535 ? port : null;
}

export interface PortQuery {
	// Empty when the query names no valid port, which matches nothing.
	ranges: [number, number][];
}

// parsePortQuery reads port:443, port:80,443 and port:8000-8100. It returns
// null when the query is not a port search.
export function parsePortQuery(query: string): PortQuery | null {
	const q = query.trim().toLowerCase();
	if (!q.startsWith('port:')) return null;
	const ranges: [number, number][] = [];
	for (const part of q.slice(5).split(',')) {
		const [low, high = low, ...rest] = part.trim().split('-');
		const from = parsePort(low.trim());
		const to = parsePort(high.trim());
		if (rest.length > 0 || from === null || to === null || from > to) return { ranges: [] };
		ranges.push([from, to]);
	}
	return { ranges };
}

export function portMatches(query: PortQuery, ports: Iterable<number>): boolean {
	if (query.ranges.length === 0) return false;
	for (const port of ports) {
		for (const [from, to] of query.ranges) {
			if (port >= from && port <= to) return true;
		}
	}
	return false;
}

export interface Cidr {
	bytes: number[];
	bits: number;
}

function ipv4Bytes(text: string): number[] | null {
	const parts = text.split('.');
	if (parts.length !== 4) return null;
	const bytes: number[] = [];
	for (const part of parts) {
		if (!/^\d{1,3}$/.test(part) || Number(part) > 255) return null;
		bytes.push(Number(part));
	}
	return bytes;
}

function ipv6Bytes(text: string): number[] | null {
	if (!text.includes(':')) return null;
	let body = text;
	let tail: number[] = [];
	// An embedded IPv4 tail, as in ::ffff:10.0.0.1.
	if (body.includes('.')) {
		const cut = body.lastIndexOf(':');
		const v4 = ipv4Bytes(body.slice(cut + 1));
		if (!v4) return null;
		tail = v4;
		body = body.slice(0, cut + 1) + '0:0';
	}
	const halves = body.split('::');
	if (halves.length > 2) return null;
	const groups = (half: string) => (half === '' ? [] : half.split(':'));
	const left = groups(halves[0]);
	const right = halves.length === 2 ? groups(halves[1]) : [];
	const count = left.length + right.length;
	if (halves.length === 1 ? count !== 8 : count > 7) return null;
	const all = [...left, ...Array<string>(8 - count).fill('0'), ...right];
	const bytes: number[] = [];
	for (const group of all) {
		if (!/^[0-9a-f]{1,4}$/i.test(group)) return null;
		const value = parseInt(group, 16);
		bytes.push(value >> 8, value & 0xff);
	}
	return tail.length ? [...bytes.slice(0, 12), ...tail] : bytes;
}

function ipBytes(text: string): number[] | null {
	return text.includes(':') ? ipv6Bytes(text) : ipv4Bytes(text);
}

// parseCidr reads 10.20.0.0/24 or fd7a:115c:a1e0::/48. Null for anything else.
export function parseCidr(text: string): Cidr | null {
	const match = /^([^/\s]+)\/(\d{1,3})$/.exec(text.trim());
	if (!match) return null;
	const bytes = ipBytes(match[1]);
	if (!bytes) return null;
	const bits = Number(match[2]);
	return bits <= bytes.length * 8 ? { bytes, bits } : null;
}

export function cidrContains(cidr: Cidr, address: string): boolean {
	const bytes = ipBytes(address);
	if (!bytes || bytes.length !== cidr.bytes.length) return false;
	for (let i = 0, left = cidr.bits; left > 0; i++, left -= 8) {
		const mask = left >= 8 ? 0xff : (0xff << (8 - left)) & 0xff;
		if ((bytes[i] & mask) !== (cidr.bytes[i] & mask)) return false;
	}
	return true;
}
