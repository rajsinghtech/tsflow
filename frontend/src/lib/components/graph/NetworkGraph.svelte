<script lang="ts">
	import type { NetworkLink, NetworkNode } from '#lib/types';
	import { usesFullGraph } from '#lib/graph/threshold';
	import { debouncedFilterStore } from '#lib/stores/filter-store';
	import { groupedView, narrowServerGraph, narrowState } from '#lib/stores/server-graph-store';
	import FullNetworkGraph from './FullNetworkGraph.svelte';
	import LargeNetworkGraph from './LargeNetworkGraph.svelte';
	import NoMatches from './NoMatches.svelte';

	interface Props {
		nodes: NetworkNode[];
		edges: NetworkLink[];
	}

	let { nodes, edges }: Props = $props();
	const settling = $derived($narrowState.state !== 'idle');
</script>

{#snippet status()}
	{#if $narrowState.state === 'loading'}
		<span class="text-muted-foreground">Loading matching devices...</span>
	{:else if $narrowState.state === 'error'}
		<span class="text-destructive">Couldn't load matching devices: {$narrowState.message}</span>
		<button type="button" class="ml-2 text-primary hover:underline" onclick={() => narrowServerGraph($debouncedFilterStore, true)}>Retry</button>
	{/if}
{/snippet}

{#if settling && !$groupedView && nodes.length === 0}
	<!-- The empty result belongs to the previous search. -->
	<div class="flex h-full items-center justify-center p-6 text-center text-sm" role="status">{@render status()}</div>
{:else}
	{#if settling}
		<div class="pointer-events-none relative z-20 flex h-0 justify-center">
			<div class="pointer-events-auto mt-3 h-fit rounded-md border border-border bg-card/95 px-3 py-1.5 text-sm shadow" role="status">
				{@render status()}
			</div>
		</div>
	{/if}

	{#if $groupedView}
		<LargeNetworkGraph {nodes} {edges} server={$groupedView} />
	<!-- The graphs keep their last layout for an empty list. -->
	{:else if nodes.length === 0}
		<NoMatches />
	{:else if usesFullGraph(nodes.length)}
		<FullNetworkGraph {nodes} {edges} />
	{:else}
		<LargeNetworkGraph {nodes} {edges} />
	{/if}
{/if}
