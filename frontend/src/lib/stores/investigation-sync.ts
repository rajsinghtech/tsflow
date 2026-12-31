import { replaceState } from '$app/navigation';
import { page } from '$app/state';
import { derived, get } from 'svelte/store';
import {
	decodeInvestigation,
	encodeInvestigation,
	encodeTypes,
	hasInvestigation,
	resolveLinkedNode
} from '#lib/utils/investigation-url';
import { filterStore } from './filter-store';
import { devices, processedNetwork, records, services } from './network-store';
import { currentTailnet } from './tailnet-store';
import { setLinkDecorator } from './time-range-history';
import { uiStore } from './ui-store';

// Keeps the Traffic page's search, selection and traffic types in the address
// bar, so copying the address or using Copy link shares the investigation.

let writeTypes = false;
let resync: (() => void) | null = null;

// restoreInvestigation applies what a link carries. A link without any of it
// leaves the current view alone, which is how in-app navigation arrives.
export function restoreInvestigation(search: string) {
	const params = new URLSearchParams(search);
	if (!hasInvestigation(params)) return;
	const state = decodeInvestigation(params);
	filterStore.restoreSearch(state.search);
	if (state.trafficTypes) {
		filterStore.restoreTrafficTypes(state.trafficTypes);
		writeTypes = true;
	}
	if (state.nodeId) uiStore.selectNode(state.nodeId);
	else if (state.edgeId) uiStore.selectEdge(state.edgeId);
	else uiStore.clearSelection();
}

// followNavigation handles a real navigation that keeps the Traffic page
// mounted, such as clicking the Traffic tab again. A link with its own
// investigation applies; one without gets the current view written back.
export function followNavigation(search: string) {
	if (!resync) return;
	restoreInvestigation(search);
	resync();
}

function withInvestigation(url: URL, includeTypes: boolean): URL {
	const filters = get(filterStore);
	const ui = get(uiStore);
	const search = filters.search.trim();
	// Traffic types are a saved preference on each side, so any shared view
	// names them outright.
	const types = includeTypes || writeTypes || !!search || !!ui.selectedNodeId || !!ui.selectedEdgeId;
	const next = new URL(url);
	const params = encodeInvestigation(url.searchParams, {
		search,
		nodeId: ui.selectedNodeId,
		edgeId: ui.selectedEdgeId,
		trafficTypes: types ? filters.trafficTypes : null
	});
	// A viewer who sees one of several tailnets has no tailnet in the address.
	// Name it, or a recipient with wider access opens another tailnet.
	const only = get(currentTailnet)?.id;
	if (types && only && only !== 'default' && !params.has('tailnet')) params.set('tailnet', only);
	next.search = params.toString();
	return next;
}

// startInvestigationSync mirrors later changes into the address bar. Call it
// after the first load. Returns the function that stops it.
export function startInvestigationSync(): () => void {
	let timer: ReturnType<typeof setTimeout> | null = null;
	let stopped = false;
	let lastTypes = encodeTypes(get(filterStore).trafficTypes);

	const write = () => {
		timer = null;
		if (stopped || window.location.pathname !== '/') return;
		const current = new URL(window.location.href);
		const next = withInvestigation(current, false);
		if (next.searchParams.toString() === current.searchParams.toString()) return;
		// SvelteKit writes asynchronously. Look again in case another writer
		// replaced the address in between.
		void Promise.resolve(replaceState(next, page.state)).then(schedule, () => {});
	};
	// Deferred so a tailnet or range write from the same tick lands first.
	const schedule = () => {
		if (!stopped && timer === null) timer = setTimeout(write, 0);
	};

	const stops = [
		filterStore.subscribe((filters) => {
			const types = encodeTypes(filters.trafficTypes);
			if (types !== lastTypes) {
				lastTypes = types;
				writeTypes = true;
			}
			schedule();
		}),
		uiStore.subscribe(schedule),
		derived([processedNetwork, devices, services, records], (all) => all).subscribe(([network, $devices, $services, $records]) => {
			const wanted = get(uiStore).selectedNodeId;
			if (!wanted) return;
			const id = resolveLinkedNode(network.nodes, wanted, { devices: $devices, services: $services, records: $records });
			if (id && id !== wanted) uiStore.selectNode(id);
		})
	];

	// Back and Forward between time ranges keep the current investigation.
	window.addEventListener('popstate', schedule);
	setLinkDecorator((url) => withInvestigation(url, true));
	resync = schedule;

	return () => {
		stopped = true;
		if (timer !== null) clearTimeout(timer);
		for (const stop of stops) stop();
		window.removeEventListener('popstate', schedule);
		setLinkDecorator(null);
		resync = null;
	};
}

export function resetInvestigationSyncForTests() {
	writeTypes = false;
}
