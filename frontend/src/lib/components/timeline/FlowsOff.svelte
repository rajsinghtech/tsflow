<script lang="ts">
	import { ScrollText } from 'lucide-svelte';
	import { auditAllowed } from '#lib/stores/viewer-store';
	import { currentTailnet, refreshTailnetStatus, selectedTailnetId } from '#lib/stores/tailnet-store';
	import { hrefWithTailnet } from '#lib/services/tailnet-query';

	const failure = $derived($currentTailnet?.poller.lastError?.trim() ?? '');

	// The time bar that polls status is hidden here, so watch for recovery.
	$effect(() => {
		if (!failure) return;
		const timer = setInterval(() => void refreshTailnetStatus(), 30_000);
		return () => clearInterval(timer);
	});
</script>

<div class="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center" role="status" data-testid="flows-off">
	<ScrollText class="h-8 w-8 text-muted-foreground" aria-hidden="true" />
	{#if failure}
		<p class="font-medium">Can't connect to {$currentTailnet?.displayName ?? 'this tailnet'}</p>
		<p class="max-w-md break-words font-mono text-xs text-destructive" data-testid="flows-off-error">{failure}</p>
	{:else}
		<p class="font-medium">{$auditAllowed ? 'This tailnet is audit only' : 'Flow logs are off for this tailnet'}</p>
		<p class="max-w-md text-sm text-muted-foreground">
			tsflow doesn't collect network flow logs for {$currentTailnet?.displayName ?? 'this tailnet'}, so there is no traffic to show.
		</p>
	{/if}
	{#if $auditAllowed}
		<a
			class="mt-1 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--color-ring)]"
			href={hrefWithTailnet('/audit', $selectedTailnetId)}
		>
			Open audit log
		</a>
	{/if}
</div>
