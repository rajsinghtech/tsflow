<script lang="ts">
	import { AlertTriangle } from 'lucide-svelte';
	import type { UnevaluatedSelector } from '#lib/policy-engine/types';

	let { items }: { items: UnevaluatedSelector[] } = $props();

	const MAX_REASONS = 3;
	const MAX_SELECTORS = 3;

	const groups = $derived.by(() => {
		const byReason = new Map<string, string[]>();
		for (const item of items) {
			const list = byReason.get(item.reason) ?? [];
			if (!list.includes(item.selector)) list.push(item.selector);
			byReason.set(item.reason, list);
		}
		return [...byReason].map(([reason, selectors]) => ({ reason, selectors }));
	});
	const count = $derived(new Set(items.map((item) => item.selector)).size);
</script>

{#if items.length > 0}
	<div role="status" class="mt-1.5 rounded border border-amber-500/40 bg-amber-500/10 px-2 py-1.5 text-xs text-amber-800 dark:text-amber-300">
		<div class="flex items-start gap-1.5">
			<AlertTriangle class="mt-0.5 h-3 w-3 shrink-0" />
			<span>
				<span class="font-semibold">Partial result.</span>
				{count} {count === 1 ? 'selector' : 'selectors'} could not be evaluated, so more rules may apply.
			</span>
		</div>
		<ul class="mt-1 space-y-0.5 pl-4.5 text-[11px] break-words">
			{#each groups.slice(0, MAX_REASONS) as group}
				<li title={group.selectors.join(', ')}>
					<span class="font-mono">{group.selectors.slice(0, MAX_SELECTORS).join(', ')}</span>{#if group.selectors.length > MAX_SELECTORS}
						{' '}and {group.selectors.length - MAX_SELECTORS} more{/if}: {group.reason}
				</li>
			{/each}
			{#if groups.length > MAX_REASONS}
				<li title={groups.slice(MAX_REASONS).map((g) => `${g.selectors.join(', ')}: ${g.reason}`).join('\n')}>
					+{groups.length - MAX_REASONS} more reasons
				</li>
			{/if}
		</ul>
	</div>
{/if}
