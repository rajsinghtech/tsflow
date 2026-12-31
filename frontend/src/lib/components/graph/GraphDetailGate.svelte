<script lang="ts">
	import type { Snippet } from 'svelte';
	import { detailState, syncSelection } from '#lib/stores/server-graph-store';

	// Holds back panels that read per-flow data until a server-grouped graph
	// has loaded the selection's flows.
	let { children, notice = false }: { children: Snippet; notice?: boolean } = $props();
</script>

{#if $detailState.state === 'idle'}
	{@render children()}
{:else if notice}
	<div class="flex h-32 flex-col items-center justify-center gap-2 text-sm text-muted-foreground" role="status">
		{#if $detailState.state === 'loading'}
			<p>Loading connections...</p>
		{:else}
			<p class="text-destructive">Couldn't load connections: {$detailState.message}</p>
			<button type="button" class="rounded-md border border-border px-2 py-1 text-xs hover:bg-secondary" onclick={() => syncSelection(true)}>Retry</button>
		{/if}
	</div>
{/if}
