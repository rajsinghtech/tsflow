<script lang="ts">
	import { X } from 'lucide-svelte';
	import { filterStore, uiStore } from '#lib/stores';
	import type { TrafficType } from '#lib/types';
	import { deviceScopeLabel, hasDeviceScope } from '#lib/utils/device-scope';
	import { parsePortQuery } from '#lib/utils/search-query';
	import { searchEscape } from '#lib/utils/search-keys';

	// Traffic type options including exit node traffic
	const trafficTypes: { value: TrafficType; label: string; defaultOn: boolean }[] = [
		{ value: 'virtual', label: 'Virtual', defaultOn: true },
		{ value: 'exit', label: 'Exit Node', defaultOn: false },
		{ value: 'subnet', label: 'Subnet', defaultOn: true },
		{ value: 'physical', label: 'Physical', defaultOn: false }
	];

	const selectedTrafficTypes = $derived(new Set($filterStore.trafficTypes));
	const portQuery = $derived(parsePortQuery($filterStore.search));

	function toggleTrafficType(type: string) {
		const next = new Set($filterStore.trafficTypes);
		if (next.has(type as TrafficType)) {
			next.delete(type as TrafficType);
		} else {
			next.add(type as TrafficType);
		}
		filterStore.setTrafficTypes([...next]);
	}

	function selectAllTrafficTypes() {
		filterStore.setTrafficTypes(trafficTypes.map((t) => t.value));
	}

	function clearAllTrafficTypes() {
		filterStore.setTrafficTypes([]);
	}

	// Get color for traffic type indicator
	function getTrafficTypeColor(type: string): string {
		switch (type) {
			case 'virtual':
				return 'bg-blue-500';
			case 'exit':
				return 'bg-purple-500';
			case 'subnet':
				return 'bg-green-500';
			case 'physical':
				return 'bg-amber-500';
			default:
				return 'bg-gray-500';
		}
	}
</script>

<div class="flex h-full flex-col overflow-y-auto p-4">
	<div class="mb-4 flex items-center justify-between">
		<h2 class="text-lg font-semibold">Filters</h2>
		<button
			type="button"
			class="flex h-11 w-11 items-center justify-center rounded-md border border-transparent text-muted-foreground hover:border-border hover:bg-secondary hover:text-foreground lg:h-8 lg:w-8"
			onclick={() => uiStore.toggleFilters()}
			title="Close filters"
			aria-label="Close filters"
		>
			<X class="h-4 w-4" />
		</button>
	</div>

	{#if hasDeviceScope($filterStore.deviceScope)}
		<div class="mb-4 flex items-start justify-between gap-2 rounded-md border border-border bg-secondary/40 px-3 py-2">
			<div class="min-w-0">
				<div class="text-sm font-medium">My devices</div>
				<div class="truncate text-xs text-muted-foreground">{deviceScopeLabel($filterStore.deviceScope)}</div>
			</div>
			<button
				type="button"
				class="shrink-0 rounded-md border border-border px-2 py-1 text-xs hover:bg-secondary pointer-coarse:min-h-11"
				onclick={() => filterStore.clearDeviceScope()}
			>
				Clear
			</button>
		</div>
	{/if}

	<!-- Search -->
	<div class="mb-4">
		<label for="search-input" class="mb-1 block text-sm font-medium">Search</label>
		<div class="relative">
			<input
				id="search-input"
				type="text"
				placeholder="Search devices, tag:k8s, port:443..."
				class="w-full rounded-md border border-input bg-background py-2 pl-3 pr-8 text-sm pointer-coarse:min-h-11 pointer-coarse:pr-11 pointer-coarse:text-base"
				value={$filterStore.search}
				oninput={(e) => filterStore.setSearch(e.currentTarget.value)}
				onkeydown={(e) => {
					if (e.key !== 'Escape') return;
					if (searchEscape(e.currentTarget.value) === 'clear') filterStore.restoreSearch('');
					else e.currentTarget.blur();
				}}
				autocomplete="off"
				spellcheck="false"
				aria-keyshortcuts="/"
			/>
			{#if $filterStore.search}
				<button
					type="button"
					onclick={() => filterStore.setSearch('')}
					class="absolute right-1.5 top-1/2 flex h-7 w-7 pointer-coarse:right-0 pointer-coarse:h-11 pointer-coarse:w-11 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground"
					title="Clear search"
					aria-label="Clear search"
				>
					<X class="h-4 w-4" />
				</button>
			{/if}
		</div>
		{#if portQuery && portQuery.ranges.length === 0}
			<p class="mt-1 text-xs text-destructive" role="status">Enter a port from 1 to 65535, such as port:443, port:80,443 or port:8000-8100.</p>
		{:else if portQuery}
			<p class="mt-1 text-xs text-muted-foreground" role="status">
				Shows connections that used this port. Byte totals cover all of each connection's traffic. Only the 20 busiest ports of a connection are kept, so quieter ports can be missing.
			</p>
		{/if}
		<ul class="mt-1 space-y-0.5 text-xs text-muted-foreground">
			<li>• <span class="text-primary">tag:k8s</span> - Find devices with specific tags</li>
			<li>• <span class="text-primary">ip:100.88</span> - Find devices by IP address</li>
			<li>• <span class="text-primary">10.0.0.0/24</span> - Find addresses in a subnet</li>
			<li>• <span class="text-primary">port:443</span> - Find connections by port</li>
			<li>• <span class="text-primary">alice@example.com</span> - Find devices by user login</li>
			<li>• <span class="text-primary">user@alice</span> - Find devices by part of a login</li>
			<li>• Regular text searches device names, IPs, and tags</li>
		</ul>
	</div>

	<!-- Traffic Type -->
	<fieldset class="mb-4">
		<legend class="mb-1 block text-sm font-medium">Traffic Type</legend>
		<div class="space-y-1">
			{#each trafficTypes as type}
				<label class="flex items-center gap-2 text-sm">
					<input
						type="checkbox"
						class="rounded border-input"
						checked={selectedTrafficTypes.has(type.value)}
						onchange={() => toggleTrafficType(type.value)}
					/>
					<span class="flex items-center gap-1">
						<span class="h-2 w-2 rounded-full {getTrafficTypeColor(type.value)}"></span>
						{type.label}
					</span>
				</label>
			{/each}
		</div>
		<div class="mt-2 flex gap-2 text-xs">
			<button onclick={selectAllTrafficTypes} class="rounded-md border border-border px-2 py-1 hover:bg-secondary pointer-coarse:min-h-11 pointer-coarse:min-w-11">All</button
			>
			<button onclick={clearAllTrafficTypes} class="rounded-md border border-border px-2 py-1 hover:bg-secondary pointer-coarse:min-h-11">
				None ({selectedTrafficTypes.size})
			</button>
		</div>
	</fieldset>

</div>
