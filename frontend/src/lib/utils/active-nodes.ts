// Active device totals come from the overview count of distinct nodes in the
// window. The top-talkers ranking is capped, so its length is not a population.

export function resolveActiveNodeCount(totalNodes: number | null | undefined): number {
	if (typeof totalNodes !== 'number' || !Number.isFinite(totalNodes) || totalNodes < 0) return 0;
	return Math.trunc(totalNodes);
}

// Traffic view uses the graph, which already includes every node in that
// window. Once overview stats are loaded, other pages use that distinct count
// instead of the capped talker list. Before they load, a graph count is still
// a real population.
export function headerNodeCount(
	networkNodes: number,
	totalNodes: number | null | undefined,
	statsLoaded: boolean,
	useNetwork: boolean
): number {
	if (useNetwork && networkNodes > 0) return networkNodes;
	if (statsLoaded) return resolveActiveNodeCount(totalNodes);
	if (networkNodes > 0) return networkNodes;
	return 0;
}

// The graph's count is device pairs (Analytics calls it Unique Pairs); the
// stats summary's count is flows. The header labels whichever it shows.
export function headerLinkLabel(useNetwork: boolean): 'pairs' | 'flows' {
	return useNetwork ? 'pairs' : 'flows';
}

export function averageBytesPerNode(totalBytes: number, nodeCount: number): number {
	if (!Number.isFinite(totalBytes) || totalBytes <= 0 || nodeCount <= 0) return 0;
	return totalBytes / nodeCount;
}

// The header's traffic summary comes from the graph (Traffic) or the overview
// stats (Analytics). Other pages load neither, so a summary there would read
// as an idle tailnet. Show it on those two pages, or when graph data is
// already loaded.
export function headerShowsStats(path: string, hasNetworkData: boolean): boolean {
	return path === '/' || path === '/analytics' || hasNetworkData;
}

// Header totals are unknown until the graph or overview stats load for this
// window (for example, opening the Policy page directly). Show a placeholder
// instead of a zero that reads as an empty tailnet.
export const HEADER_STAT_PLACEHOLDER = '—';

export function headerStat<T>(loaded: boolean, value: T, format: (value: T) => string = String): string {
	return loaded ? format(value) : HEADER_STAT_PLACEHOLDER;
}

// Whether the header counts from the graph. On Traffic it always does once
// the graph has loaded, so a filter that empties it reads zero instead of
// falling back to totals left over from Analytics.
export function headerUsesNetwork(path: string, hasNetworkData: boolean, networkLoaded: boolean, statsReady: boolean): boolean {
	if (path === '/' && networkLoaded) return true;
	return !statsReady && hasNetworkData;
}
