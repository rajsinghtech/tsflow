// Tailnet query state for API calls. One tailnet leaves this unset so data
// URLs stay the same as a single-tailnet install.

let loader: (() => Promise<void>) | null = null;
let ready: Promise<void> | null = null;
let activeId: string | null = null;

export interface TailnetPollerStatus {
	running: boolean;
	lastPollTime?: string;
	pollErrors?: number;
	lastError?: string;
	// flowBackend is off for a tailnet that collects no flow logs.
	flowBackend?: string;
}

export interface TailnetInfo {
	id: string;
	displayName: string;
	// The tailnet name. The API only sends it when a display name is set,
	// and displayName then holds that label.
	tailnet?: string;
	poller: TailnetPollerStatus;
}

// The small line under a tailnet's label in the switcher: the tailnet name
// when a display name replaced it, then the id, each only when it adds
// something the label doesn't already say.
export function tailnetSubtitle(tailnet: Pick<TailnetInfo, 'id' | 'displayName' | 'tailnet'>): string {
	const parts: string[] = [];
	const name = tailnet.tailnet?.trim() ?? '';
	if (name && name !== tailnet.displayName) parts.push(name);
	if (tailnet.id !== tailnet.displayName && tailnet.id !== name) parts.push(tailnet.id);
	return parts.join(' · ');
}

// Tailscale's opaque tailnet ids, such as T1234abcd11CNTRL.
const OPAQUE_TAILNET = /^T[A-Za-z0-9]+CNTRL$/;

// readableTailnetLabel swaps an opaque tailnet id for the id the operator
// chose, when that id says more. Any other label is kept.
export function readableTailnetLabel(id: string, label: string): string {
	if (!OPAQUE_TAILNET.test(label) || !id || id === 'default' || OPAQUE_TAILNET.test(id)) return label;
	return id;
}

export function flowsOff(tailnet: Pick<TailnetInfo, 'poller'> | null | undefined): boolean {
	return tailnet?.poller?.flowBackend === 'off';
}

export function setTailnetLoader(fn: () => Promise<void>) {
	loader = fn;
}

export function activeTailnet(): string | null {
	return activeId;
}

export function setActiveTailnet(id: string | null) {
	activeId = id;
}

// The first data call waits for GET /api/tailnets. Later calls reuse that result.
export function ensureTailnetQuery(): Promise<void> {
	if (!ready) {
		ready = (async () => {
			if (!loader) {
				await import('#lib/stores/tailnet-store');
			}
			if (loader) await loader();
		})();
	}
	return ready;
}

export function withTailnet(endpoint: string): string {
	if (!activeId) return endpoint;
	const join = endpoint.includes('?') ? '&' : '?';
	return `${endpoint}${join}tailnet=${encodeURIComponent(activeId)}`;
}

export function tailnetParamFromSearch(search: string): string | null {
	const raw = search.startsWith('?') ? search.slice(1) : search;
	const value = new URLSearchParams(raw).get('tailnet')?.trim() ?? '';
	return value || null;
}

// With one tailnet the selection is omitted. With several, keep a valid URL
// value, otherwise id default, otherwise the first configured id.
export function chooseTailnet(list: TailnetInfo[], requested: string | null): string | null {
	if (list.length < 2) return null;
	if (requested && list.some((tailnet) => tailnet.id === requested)) return requested;
	if (list.some((tailnet) => tailnet.id === 'default')) return 'default';
	return list[0]?.id ?? null;
}

// unknownTailnet is the requested id when the list has no such tailnet, so
// the page can say it fell back to another one. An empty list (no list
// endpoint, or a failed lookup) can't tell, so it reports nothing.
export function unknownTailnet(list: TailnetInfo[], requested: string | null): string | null {
	if (!requested || list.length === 0) return null;
	return list.some((tailnet) => tailnet.id === requested) ? null : requested;
}

export function searchWithTailnet(currentSearch: string, id: string | null): string {
	const params = new URLSearchParams(currentSearch.startsWith('?') ? currentSearch.slice(1) : currentSearch);
	if (id) params.set('tailnet', id);
	else params.delete('tailnet');
	const next = params.toString();
	return next ? `?${next}` : '';
}

export function hrefWithTailnet(path: string, id: string | null): string {
	if (!id) return path;
	const hashAt = path.indexOf('#');
	const hash = hashAt >= 0 ? path.slice(hashAt) : '';
	const withoutHash = hashAt >= 0 ? path.slice(0, hashAt) : path;
	const queryAt = withoutHash.indexOf('?');
	const pathname = queryAt >= 0 ? withoutHash.slice(0, queryAt) : withoutHash;
	const search = queryAt >= 0 ? withoutHash.slice(queryAt) : '';
	return pathname + searchWithTailnet(search, id) + hash;
}

export function resetTailnetQueryForTests() {
	activeId = null;
	ready = null;
}
