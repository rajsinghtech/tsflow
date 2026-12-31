<script lang="ts">
	import { rawLogs, uiStore, filteredNodes, filteredEdges, processedNetwork, filterStore, debouncedFilterStore, devices, services, primaryMatchedNodes } from '#lib/stores';
	import { formatBytes, formatTime, extractIP, extractPort, isValidIPv4, isIPv6 } from '#lib/utils';
	import { ArrowRight, ArrowUpDown } from 'lucide-svelte';
	import { hasStoredData } from '#lib/stores';
	import { storedCoverage } from '#lib/stores/traffic-shape';
	import { storedRangeLabel } from '#lib/components/timeline/range-coverage';
	import { loadTimeZone } from '#lib/components/timeline/time-range-url';
	
	import { parsePortQuery } from '#lib/utils/search-query';
	import { hasDeviceScope } from '#lib/utils/device-scope';
	import { appliedNarrowing, partialFlows } from '#lib/stores/partial-flows';
	import { ariaSort } from './log-sort';
	import { MAX_VISIBLE_ROWS, filterRows, flattenLogs, nodeKeys, portSummary, rowCountLabel, sortRows, summarizeRows, type LogRow, type SortField } from './log-rows';

	// Rows are totals over the selected window, so every row carries the
	// window end rather than the time the traffic happened.
	const TIME_HEADER_TITLE = 'Rows are totals for the selected window. This is when the window ends, not when the traffic happened.';
	let sortField: SortField = $state('logged');
	let sortDir: 'asc' | 'desc' = $state('desc');

	// Derive a display name for a device, skipping "localhost" (common on mobile devices)
	function deviceDisplayName(device: { hostname?: string; name: string }): string {
		const name = device.hostname && device.hostname !== 'localhost'
			? device.hostname
			: isValidIPv4(device.name) || isIPv6(device.name)
				? device.name
				: device.name.split('.')[0] || device.name;
		return formatUnknownNodeName(name);
	}

	function formatUnknownNodeName(value: string): string {
		if (/^[A-Za-z0-9]{8,}CNTRL$/.test(value)) {
			return `Unknown Tailscale node ${value.slice(0, 4)}`;
		}
		return value;
	}

	// Build IP to device name lookup map
	const ipToDevice = $derived.by(() => {
		const map = new Map<string, string>();
		for (const device of $devices) {
			const displayName = deviceDisplayName(device);
			for (const addr of device.addresses) {
				map.set(addr, displayName);
			}
		}
		return map;
	});

	// Build device ID to device name lookup map (for aggregated flows)
	const deviceIdToName = $derived.by(() => {
		const map = new Map<string, string>();
		for (const device of $devices) {
			const displayName = deviceDisplayName(device);
			map.set(device.id, displayName);
		}
		return map;
	});

	// Build device ID to primary IP mapping (for resolving aggregated flow addresses)
	const deviceIdToIP = $derived.by(() => {
		const map = new Map<string, string>();
		for (const device of $devices) {
			if (device.addresses.length > 0) {
				map.set(device.id, device.addresses[0]);
			}
		}
		return map;
	});

	// Build service IP to service name lookup map
	const ipToService = $derived.by(() => {
		const map = new Map<string, string>();
		for (const [, service] of Object.entries($services)) {
			const displayName = service.name.replace(/^svc:/, '');
			for (const addr of service.addrs || []) {
				map.set(addr, displayName);
			}
		}
		return map;
	});

	// Resolve an address (could be IP:port or device ID) to its IP.
	// Aggregated flows may use device IDs as src/dst instead of IP:port.
	function resolveToNodeIP(address: string): string {
		const ip = extractIP(address);
		return deviceIdToIP.get(ip) || ip;
	}

	// Helper to resolve IP or device ID to device/service name
	function resolveIP(address: string): { ip: string; port?: string; deviceName?: string } {
		const ip = extractIP(address);
		const parsedPort = extractPort(address);
		const port = parsedPort === null ? undefined : String(parsedPort);
		// Check real devices and VIP services (keyed by actual address) before
		// falling back to deviceIdToName, whose keys include synthetic
		// devices' self-referential IDs (raw IP strings for unresolved
		// aggregated-flow endpoints) that would otherwise shadow a real
		// service name for the same address.
		let deviceName = ipToDevice.get(ip);
		if (!deviceName) {
			deviceName = ipToService.get(ip);
		}
		if (!deviceName) {
			deviceName = deviceIdToName.get(ip);
		}
		return { ip, port, deviceName };
	}

	// Every pair in the window, flattened once per data load.
	const allRows = $derived(flattenLogs($rawLogs, resolveToNodeIP));

	const search = $derived($appliedNarrowing?.search ?? $debouncedFilterStore.search);
	const scoped = $derived(hasDeviceScope($appliedNarrowing ? $appliedNarrowing.deviceScope : $debouncedFilterStore.deviceScope));

	// Filter each row by selection, search, and traffic type. A selection
	// wins over the search. Nothing is capped here. Selections are looked up
	// in the whole graph, because a selected neighbor's rows include
	// connections the search hides there.
	const findNode = (id: string) => $filteredNodes.find((n) => n.id === id) ?? $processedNetwork.nodes.find((n) => n.id === id);

	const matchingRows = $derived.by(() => {
		const selectedNodeId = $uiStore.selectedNodeId;
		const selectedEdgeId = $uiStore.selectedEdgeId;
		const trafficTypes = $debouncedFilterStore.trafficTypes;
		// The graph drops other connections under a port search, selection or not.
		const ports = parsePortQuery(search);

		if (selectedNodeId) {
			const node = findNode(selectedNodeId);
			return node ? filterRows(allRows, { trafficTypes, ports, touching: nodeKeys([node]) }) : [];
		}

		if (selectedEdgeId) {
			const edge = $filteredEdges.find((e) => e.id === selectedEdgeId) ?? $processedNetwork.links.find((e) => e.id === selectedEdgeId);
			if (!edge) return [];
			const endpoint = (id: string, original: string) => {
				const node = findNode(id);
				const keys = nodeKeys(node ? [node] : [{ id }]);
				keys.add(original);
				return keys;
			};
			return filterRows(allRows, {
				trafficTypes,
				ports,
				between: { source: endpoint(edge.source, edge.originalSource), target: endpoint(edge.target, edge.originalTarget) }
			});
		}

		if (search.trim() || scoped) {
			return filterRows(allRows, { trafficTypes, ports, touching: nodeKeys($primaryMatchedNodes) });
		}

		return filterRows(allRows, { trafficTypes });
	});

	const hasRawLogs = $derived($rawLogs.length > 0);

	// Sort every matching row, then cap what is rendered.
	const sortedRows = $derived(sortRows(matchingRows, sortField, sortDir));
	const visibleRows = $derived(sortedRows.slice(0, MAX_VISIBLE_ROWS));
	const isTruncated = $derived(sortedRows.length > visibleRows.length);

	// Totals cover every matching row, including those past the cap.
	const entrySummary = $derived(summarizeRows(matchingRows));

	function toggleSort(field: SortField) {
		if (sortField === field) {
			sortDir = sortDir === 'desc' ? 'asc' : 'desc';
		} else {
			sortField = field;
			sortDir = 'desc';
		}
	}

	function sortIndicator(field: SortField): string {
		if (sortField !== field) return '';
		return sortDir === 'desc' ? ' \u25BE' : ' \u25B4';
	}

	function getTrafficTypeColor(type: string): string {
		switch (type) {
			case 'virtual': return 'text-traffic-virtual';
			case 'exit': return 'text-purple-400';
			case 'subnet': return 'text-traffic-subnet';
			case 'physical': return 'text-traffic-physical';
			default: return 'text-muted-foreground';
		}
	}

	function getTrafficTypeBgColor(type: string): string {
		switch (type) {
			case 'virtual': return 'bg-traffic-virtual/20';
			case 'exit': return 'bg-purple-500/20';
			case 'subnet': return 'bg-traffic-subnet/20';
			case 'physical': return 'bg-traffic-physical/20';
			default: return 'bg-muted';
		}
	}

	function capitalizeFirst(str: string): string {
		return str.charAt(0).toUpperCase() + str.slice(1);
	}

	function handleLogClick(entry: LogRow) {
		const srcIP = entry.srcKey;
		const dstIP = entry.dstKey;

		const findEdgeByIPs = (edges: typeof $filteredEdges) => {
			return edges.find((edge) => {
				return (
					(edge.originalSource === srcIP && edge.originalTarget === dstIP) ||
					(edge.originalSource === dstIP && edge.originalTarget === srcIP)
				);
			});
		};

		let matchingEdge = findEdgeByIPs($filteredEdges);
		if (!matchingEdge) {
			matchingEdge = findEdgeByIPs($processedNetwork.links);
		}

		if (matchingEdge) {
			uiStore.selectEdge(matchingEdge.id);
		}
	}
</script>

<div class="flex h-full flex-col">
	<div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-border p-2 sm:p-3">
		<div>
			<h2 class="text-sm font-semibold">Network Logs</h2>
			<p class="text-xs text-muted-foreground">
				{#if $uiStore.selectedNodeId}
					Showing logs for selected node
				{:else if $uiStore.selectedEdgeId}
					Showing logs for selected connection
				{:else if search.trim()}
					Showing flows that match your search
				{:else if scoped}
					Showing flows of your devices
				{:else}
					Showing totals for the window (select a node or edge to filter)
				{/if}
				{#if $filterStore.trafficTypes.length > 0}
					<span class="text-primary"> · Filtered: {$filterStore.trafficTypes.join(', ')}</span>
				{/if}
				{#if $uiStore.selectedNodeId || $uiStore.selectedEdgeId}
					<span> · <button type="button" class="text-primary underline-offset-2 hover:underline" onclick={() => uiStore.clearSelection()}>Clear selection</button></span>
				{/if}
			</p>
		</div>
		<div class="flex flex-wrap items-center justify-end gap-x-3 gap-y-1">
			{#if sortField !== 'logged' || sortDir !== 'desc'}
				<button
					class="hidden items-center gap-1 rounded px-2 py-1 text-xs text-muted-foreground hover:bg-secondary sm:flex"
					onclick={() => { sortField = 'logged'; sortDir = 'desc'; }}
				>
					<ArrowUpDown class="h-3 w-3" />
					Reset sort
				</button>
			{/if}
			<!-- In the header so the count stays visible however far the table scrolls. -->
			{#if entrySummary.count > 0}
				<div class="flex flex-wrap items-center gap-x-3 text-xs text-muted-foreground" data-testid="log-summary">
					{#if $partialFlows}
						<span title="Select a device or narrow the search to see every flow">{rowCountLabel(visibleRows.length, $partialFlows.total)} (largest only; sorting covers these)</span>
					{:else}
						<span>{rowCountLabel(visibleRows.length, entrySummary.count)}{isTruncated ? ' (search to narrow)' : ''}</span>
					{/if}
					<span class="tabular-nums">{$partialFlows ? 'Shown: ' : isTruncated ? 'All matching: ' : ''}TX {formatBytes(entrySummary.totalTx)} / RX {formatBytes(entrySummary.totalRx)}</span>
				</div>
			{/if}
		</div>
	</div>

	<div class="flex-1 overflow-auto">
		{#snippet sortButton(field: SortField, label: string)}
			<button
				type="button"
				class="cursor-pointer select-none font-medium transition-colors hover:text-foreground pointer-coarse:min-h-11 pointer-coarse:min-w-11 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--color-ring)]"
				onclick={() => toggleSort(field)}
			>{label}<span aria-hidden="true">{sortIndicator(field)}</span></button>
		{/snippet}
		<!-- Desktop/Tablet table view -->
		<table class="hidden w-full text-xs sm:table">
			<thead class="sticky top-0 bg-card">
				<tr class="border-b border-border text-left">
					<th class="px-2 py-1.5 font-medium" title={TIME_HEADER_TITLE} aria-sort={ariaSort('logged', sortField, sortDir)}>{@render sortButton('logged', 'Window end')}</th>
					<th class="px-2 py-1.5 font-medium" aria-sort={ariaSort('trafficType', sortField, sortDir)}>{@render sortButton('trafficType', 'Type')}</th>
					<th class="px-2 py-1.5 font-medium">Flow</th>
					<th class="px-2 py-1.5 font-medium" title="Service ports seen on this connection, busiest first">Ports</th>
					<th class="px-2 py-1.5 font-medium" aria-sort={ariaSort('protocol', sortField, sortDir)}>{@render sortButton('protocol', 'Proto')}</th>
					<th class="px-2 py-1.5 font-medium text-right" aria-sort={ariaSort('txBytes', sortField, sortDir)}>{@render sortButton('txBytes', 'TX')}</th>
					<th class="px-2 py-1.5 font-medium text-right" aria-sort={ariaSort('rxBytes', sortField, sortDir)}>{@render sortButton('rxBytes', 'RX')}</th>
				</tr>
			</thead>
			<tbody>
				{#each visibleRows as entry}
					{@const srcResolved = resolveIP(entry.src)}
					{@const dstResolved = resolveIP(entry.dst)}
					{@const ports = portSummary(entry.ports)}
					<tr
						class="cursor-pointer border-b border-border/50 hover:bg-secondary/50"
						onclick={() => handleLogClick(entry)}
						role="button"
						tabindex="0"
						onkeydown={(e) => e.key === 'Enter' && handleLogClick(entry)}
					>
						<td class="whitespace-nowrap px-2 py-1 pointer-coarse:py-3 text-muted-foreground">
							{formatTime(entry.logged)}
						</td>
						<td class="px-2 py-1 pointer-coarse:py-3">
							<span class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 {getTrafficTypeBgColor(entry.trafficType)} {getTrafficTypeColor(entry.trafficType)}">
								<span class="h-1.5 w-1.5 rounded-full bg-current"></span>
								{capitalizeFirst(entry.trafficType)}
							</span>
						</td>
						<td class="px-2 py-1 pointer-coarse:py-3">
							<div class="flex items-center gap-1">
								<span class="truncate" title={srcResolved.deviceName ? `${srcResolved.deviceName} (${srcResolved.ip}${srcResolved.port ? ':' + srcResolved.port : ''})` : entry.src}>
									{#if srcResolved.deviceName}
										<span class="text-primary">{srcResolved.deviceName}</span>{#if srcResolved.port}<span class="text-muted-foreground">:{srcResolved.port}</span>{/if}
									{:else}
										{entry.src}
									{/if}
								</span>
								<ArrowRight class="h-3 w-3 shrink-0 text-muted-foreground" />
								<span class="truncate" title={dstResolved.deviceName ? `${dstResolved.deviceName} (${dstResolved.ip}${dstResolved.port ? ':' + dstResolved.port : ''})` : entry.dst}>
									{#if dstResolved.deviceName}
										<span class="text-primary">{dstResolved.deviceName}</span>{#if dstResolved.port}<span class="text-muted-foreground">:{dstResolved.port}</span>{/if}
									{:else}
										{entry.dst}
									{/if}
								</span>
							</div>
						</td>
						<td class="px-2 py-1 font-mono whitespace-nowrap text-muted-foreground pointer-coarse:py-3" title={ports.full}>{ports.short}</td>
						<td class="px-2 py-1 pointer-coarse:py-3">
							<span class="font-mono">{entry.protocol}</span>
						</td>
						<td class="whitespace-nowrap px-2 py-1 pointer-coarse:py-3 text-right">{formatBytes(entry.txBytes)}</td>
						<td class="whitespace-nowrap px-2 py-1 pointer-coarse:py-3 text-right">{formatBytes(entry.rxBytes)}</td>
					</tr>
				{/each}
			</tbody>
		</table>

		<!-- Mobile card view -->
		<div class="divide-y divide-border/50 sm:hidden">
			{#each visibleRows as entry}
				{@const srcResolved = resolveIP(entry.src)}
				{@const dstResolved = resolveIP(entry.dst)}
				<button
					class="w-full px-3 py-2 text-left active:bg-secondary/50"
					onclick={() => handleLogClick(entry)}
				>
					<div class="flex items-center justify-between">
						<span class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] {getTrafficTypeBgColor(entry.trafficType)} {getTrafficTypeColor(entry.trafficType)}">
							<span class="h-1.5 w-1.5 rounded-full bg-current"></span>
							{capitalizeFirst(entry.trafficType)}
						</span>
						<span class="font-mono text-[10px] text-muted-foreground">{entry.protocol} {portSummary(entry.ports).short}</span>
					</div>
					<div class="mt-1 flex items-center gap-1 text-xs">
						<span class="truncate">
							{#if srcResolved.deviceName}
								<span class="text-primary">{srcResolved.deviceName}</span>
							{:else}
								<span class="font-mono text-[10px]">{srcResolved.ip}</span>
							{/if}
						</span>
						<ArrowRight class="h-3 w-3 shrink-0 text-muted-foreground" />
						<span class="truncate">
							{#if dstResolved.deviceName}
								<span class="text-primary">{dstResolved.deviceName}</span>
							{:else}
								<span class="font-mono text-[10px]">{dstResolved.ip}</span>
							{/if}
						</span>
					</div>
					<div class="mt-0.5 flex items-center justify-between text-[10px] text-muted-foreground">
						<span title={TIME_HEADER_TITLE}>through {formatTime(entry.logged)}</span>
						<span>TX {formatBytes(entry.txBytes)} / RX {formatBytes(entry.rxBytes)}</span>
					</div>
				</button>
			{/each}
		</div>

		{#if visibleRows.length === 0}
			<div class="flex h-32 flex-col items-center justify-center gap-1 text-sm text-muted-foreground">
				{#if !hasRawLogs && $hasStoredData}
					<p>No flows in this range</p>
					{#if $storedCoverage}
						<p class="text-xs text-muted-foreground/60">Stored data: {storedRangeLabel($storedCoverage, loadTimeZone())}</p>
					{/if}
				{:else if !hasRawLogs}
					<p>No traffic data available</p>
					<p class="text-xs text-muted-foreground/60">Waiting for network flow logs from the poller</p>
				{:else if $uiStore.selectedNodeId || $uiStore.selectedEdgeId}
					<p>No matching flows for this selection</p>
					<p class="text-xs text-muted-foreground/60">Try selecting a different node or edge</p>
				{:else if $debouncedFilterStore.search}
					<p>No flows match your search</p>
					<p class="text-xs text-muted-foreground/60">Try broadening your search query</p>
				{:else}
					<p>No flows match current filters</p>
					<p class="text-xs text-muted-foreground/60">Check traffic type filters in the sidebar</p>
				{/if}
			</div>
		{/if}
	</div>
</div>
