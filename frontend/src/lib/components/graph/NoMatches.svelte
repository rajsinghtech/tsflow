<script lang="ts">
	// Shown in place of the graph when the window has traffic but the search
	// and filters leave none of it.
	import { SearchX } from 'lucide-svelte';
	import { debouncedFilterStore, filterStore } from '#lib/stores/filter-store';
	import { processedNetwork } from '#lib/stores/network-store';
	import { findHiddenTraffic, hiddenTraffic } from '#lib/stores/hidden-traffic';
	import { hasDeviceScope } from '#lib/utils/device-scope';
	import { hiddenMatchTypes, trafficTypeList } from '#lib/utils/hidden-matches';

	const search = $derived($debouncedFilterStore.search.trim());
	const scoped = $derived(hasDeviceScope($debouncedFilterStore.deviceScope));
	const noTypes = $derived($debouncedFilterStore.trafficTypes.length === 0);
	$effect(() => {
		// Rerun when the window's data changes.
		void $processedNetwork;
		return findHiddenTraffic($debouncedFilterStore);
	});
	const hidden = $derived.by(() => {
		const found = $hiddenTraffic;
		if (found.state === 'found') return found.types;
		return found.state === 'local' ? hiddenMatchTypes($processedNetwork, $debouncedFilterStore) : [];
	});
	const hiddenLabel = $derived(trafficTypeList(hidden));

	const button = 'rounded-md border border-border px-3 py-1.5 text-sm hover:bg-secondary pointer-coarse:min-h-11';
</script>

<div class="flex h-full flex-col items-center justify-center gap-2 p-6 text-center" role="status" data-testid="no-matches">
	<SearchX class="h-8 w-8 text-muted-foreground" aria-hidden="true" />
	<p class="max-w-md font-medium break-words">
		{#if noTypes}
			No traffic types selected
		{:else if search}
			Nothing matches "{search}"
		{:else if scoped}
			None of your devices have traffic here
		{:else}
			No traffic of the selected types in this range
		{/if}
	</p>
	<p class="max-w-md text-sm text-muted-foreground">
		{#if $hiddenTraffic.state === 'loading'}
			Checking switched-off traffic types...
		{:else if $hiddenTraffic.state === 'error'}
			Couldn't check switched-off traffic types for matches.
		{:else if hidden.length > 0}
			{search ? 'There are matches' : 'There is traffic'} in {hiddenLabel}, which {hidden.length === 1 ? 'is' : 'are'} switched off.
		{:else if search}
			No device or connection in this time range matches. Try a shorter search or a wider range.
		{:else}
			Change the filters or the time range to see traffic.
		{/if}
	</p>
	<div class="mt-1 flex flex-wrap justify-center gap-2">
		{#if hidden.length > 0}
			<button
				type="button"
				class="rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground hover:bg-primary/90 pointer-coarse:min-h-11"
				onclick={() => filterStore.setTrafficTypes([...$filterStore.trafficTypes, ...hidden])}
			>
				Show {hiddenLabel}
			</button>
		{/if}
		{#if search}
			<button type="button" class={button} onclick={() => filterStore.restoreSearch('')}>Clear search</button>
		{/if}
		{#if scoped}
			<button type="button" class={button} onclick={() => filterStore.clearDeviceScope()}>Show all devices</button>
		{/if}
	</div>
</div>
