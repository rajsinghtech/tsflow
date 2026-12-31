<script lang="ts">
	import { AlertTriangle, X } from 'lucide-svelte';
	import { currentTailnet, unknownTailnetId } from '#lib/stores/tailnet-store';
</script>

{#if $unknownTailnetId && $currentTailnet}
	<div
		role="alert"
		class="flex items-center gap-2 border-t border-amber-500/40 bg-amber-500/10 px-3 py-1.5 text-sm text-amber-800 sm:px-4 dark:text-amber-300"
		data-testid="unknown-tailnet"
	>
		<AlertTriangle class="h-4 w-4 shrink-0" aria-hidden="true" />
		<p class="min-w-0 flex-1 break-words">
			Tailnet <span class="font-mono font-medium">{$unknownTailnetId}</span> from this link doesn't exist or you don't have
			access to it. You're viewing <span class="font-semibold">{$currentTailnet.displayName}</span> instead.
		</p>
		<button
			type="button"
			class="flex h-8 w-8 shrink-0 items-center justify-center rounded-md hover:bg-amber-500/20 pointer-coarse:h-11 pointer-coarse:w-11"
			aria-label="Dismiss warning"
			title="Dismiss warning"
			onclick={() => unknownTailnetId.set(null)}
		>
			<X class="h-4 w-4" />
		</button>
	</div>
{/if}
