<script lang="ts">
	import type { NetworkLink, NetworkNode } from '#lib/types';
	import { usesFullGraph } from '#lib/graph/threshold';
	import FullNetworkGraph from './FullNetworkGraph.svelte';
	import LargeNetworkGraph from './LargeNetworkGraph.svelte';
	import NoMatches from './NoMatches.svelte';

	interface Props {
		nodes: NetworkNode[];
		edges: NetworkLink[];
	}

	let { nodes, edges }: Props = $props();
</script>

<!-- The graphs keep their last layout for an empty list. -->
{#if nodes.length === 0}
	<NoMatches />
{:else if usesFullGraph(nodes.length)}
	<FullNetworkGraph {nodes} {edges} />
{:else}
	<LargeNetworkGraph {nodes} {edges} />
{/if}
