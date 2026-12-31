import { derived, get, writable } from 'svelte/store';
import {
	chooseTailnet,
	flowsOff,
	readableTailnetLabel,
	resetTailnetQueryForTests,
	setActiveTailnet,
	setTailnetLoader,
	tailnetParamFromSearch,
	unknownTailnet,
	type TailnetInfo,
	type TailnetPollerStatus
} from '#lib/services/tailnet-query';
import { uiStore } from './ui-store';
import { flowsDisabled } from './flows-off';
import { dataSourceStore } from './data-source-store';
import { clearNetworkData, loadNetworkData } from './network-store';
import { clearPolicyData, fetchAndRenderPolicy } from './policy-store';
import { clearRankingsData, loadRankings } from './rankings-store';
import { clearStatsData, loadStats } from './stats-store';

export const tailnets = writable<TailnetInfo[]>([]);
export const selectedTailnetId = writable<string | null>(null);
// The tailnet id a link asked for when this viewer has no such tailnet.
export const unknownTailnetId = writable<string | null>(null);

// The tailnet on screen, including the only one of a single-tailnet list.
export const currentTailnet = derived([tailnets, selectedTailnetId], ([$list, $id]) =>
	$list.length === 1 ? $list[0] : ($list.find((tailnet) => tailnet.id === $id) ?? null)
);
currentTailnet.subscribe((tailnet) => flowsDisabled.set(flowsOff(tailnet)));

let readSearch = (): string => (typeof window === 'undefined' ? '' : window.location.search);
let readPath = (): string => (typeof window === 'undefined' ? '/' : window.location.pathname);

export function setTailnetSearchReader(reader: () => string) {
	readSearch = reader;
}

export function setTailnetPathReader(reader: () => string) {
	readPath = reader;
}

function currentPath(): string {
	return readPath();
}

function normalizePoller(value: unknown): TailnetPollerStatus {
	const poller = value && typeof value === 'object' ? (value as Record<string, unknown>) : {};
	return {
		running: poller.running === true,
		lastPollTime: typeof poller.lastPollTime === 'string' ? poller.lastPollTime : '',
		pollErrors: typeof poller.pollErrors === 'number' ? poller.pollErrors : 0,
		lastError: typeof poller.lastError === 'string' ? poller.lastError : '',
		...(poller.flowBackend === 'off' ? { flowBackend: 'off' } : {})
	};
}

function normalizeTailnet(value: unknown): TailnetInfo | null {
	if (!value || typeof value !== 'object') return null;
	const raw = value as Record<string, unknown>;
	if (typeof raw.id !== 'string' || raw.id.trim() === '') return null;
	const displayName = typeof raw.displayName === 'string' && raw.displayName.trim() !== '' ? raw.displayName : raw.id;
	const tailnet = typeof raw.tailnet === 'string' ? raw.tailnet.trim() : '';
	// Without a display name the API sends the tailnet name as the label.
	const label = tailnet ? displayName : readableTailnetLabel(raw.id, displayName);
	if (label !== displayName) {
		return { id: raw.id, displayName: label, tailnet: displayName, poller: normalizePoller(raw.poller) };
	}
	return {
		id: raw.id,
		displayName,
		...(tailnet ? { tailnet } : {}),
		poller: normalizePoller(raw.poller)
	};
}

async function fetchTailnetList(): Promise<TailnetInfo[] | null> {
	const response = await fetch('/api/tailnets');
	// An older backend has no list endpoint. Treat that as one tailnet.
	if (response.status === 404 || !response.ok) return null;
	const data = await response.json();
	const raw = Array.isArray(data?.tailnets) ? data.tailnets : [];
	return raw.map(normalizeTailnet).filter((tailnet: TailnetInfo | null): tailnet is TailnetInfo => tailnet !== null);
}

function applyList(list: TailnetInfo[]) {
	tailnets.set(list);
	const requested = tailnetParamFromSearch(readSearch());
	const chosen = chooseTailnet(list, requested);
	unknownTailnetId.set(unknownTailnet(list, requested));
	selectedTailnetId.set(chosen);
	setActiveTailnet(chosen);
}

export async function loadTailnets(): Promise<void> {
	try {
		const list = await fetchTailnetList();
		applyList(list ?? []);
	} catch (err) {
		console.error('Failed to load tailnets:', err);
		applyList([]);
	}
}

export async function refreshTailnetStatus(): Promise<void> {
	try {
		const list = await fetchTailnetList();
		// A single tailnet without flows has no time bar to report its status.
		if (!list || (list.length < 2 && !flowsOff(list[0]))) return;
		tailnets.set(list);
	} catch (err) {
		console.error('Failed to refresh tailnets:', err);
	}
}

export function resetTailnetCaches(): void {
	dataSourceStore.resetKeepWindow();
	clearNetworkData();
	clearStatsData();
	clearRankingsData();
	clearPolicyData();
	uiStore.clearSelection();
}

async function reloadCurrentView(): Promise<void> {
	const path = currentPath();
	if (path === '/analytics') {
		await Promise.all([loadStats(), loadRankings(true)]);
		return;
	}
	if (path === '/policy') {
		await fetchAndRenderPolicy();
		return;
	}
	if (path === '/me') {
		// Me reloads on a tailnet change itself; only the new
		// tailnet's stored range is needed, not the traffic graph. A live
		// window slides to the new range and keeps its length.
		await dataSourceStore.fetchDataRange();
		return;
	}
	await loadNetworkData();
}

export async function selectTailnet(id: string): Promise<void> {
	if (!get(tailnets).some((tailnet) => tailnet.id === id)) return;
	unknownTailnetId.set(null);
	if (get(selectedTailnetId) === id) return;
	setActiveTailnet(id);
	selectedTailnetId.set(id);
	resetTailnetCaches();
	await reloadCurrentView();
}

export function resetTailnetStateForTests() {
	resetTailnetQueryForTests();
	tailnets.set([]);
	selectedTailnetId.set(null);
	unknownTailnetId.set(null);
	readSearch = () => (typeof window === 'undefined' ? '' : window.location.search);
	readPath = () => (typeof window === 'undefined' ? '/' : window.location.pathname);
}

setTailnetLoader(loadTailnets);
