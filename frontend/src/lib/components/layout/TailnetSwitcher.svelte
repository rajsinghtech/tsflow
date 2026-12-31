<script lang="ts">
	import { ChevronDown } from 'lucide-svelte';
	import { page } from '$app/state';
	import { replaceState } from '$app/navigation';
	import { get } from 'svelte/store';
	import { refreshTailnetStatus, selectTailnet, selectedTailnetId, tailnets } from '#lib/stores/tailnet-store';
	import { flowsOff, tailnetSubtitle } from '#lib/services/tailnet-query';
	import { auditAllowed } from '#lib/stores/viewer-store';

	let open = $state(false);
	// Last id written to the address bar. Stops the URL sync from running again
	// when SvelteKit reports the same navigation back to this component.
	let urlTailnet = $state<string | null>(null);

	const selected = $derived($tailnets.find((tailnet) => tailnet.id === $selectedTailnetId) ?? null);
	const offLabel = $derived($auditAllowed ? 'Audit only' : 'No flow logs');
	const statusLabel = $derived.by(() => {
		if (!selected) return '';
		const status =
			selected.poller.lastError ||
			(flowsOff(selected) ? offLabel : selected.poller.running ? 'Poller running' : 'Poller stopped');
		return selected.tailnet ? `${selected.tailnet}: ${status}` : status;
	});

	// Keep the choice in the address bar without dropping other query params.
	$effect(() => {
		const chosen = $selectedTailnetId;
		if (!chosen || urlTailnet === chosen) return;
		urlTailnet = chosen;
		const current = new URL(window.location.href);
		if (current.searchParams.get('tailnet') === chosen) return;
		current.searchParams.set('tailnet', chosen);
		void replaceState(current, page.state);
	});

	// Back and forward restore the tailnet from the URL. This reads the URL the
	// browser went back to, not page.url: the shallow replaceState above never
	// updates page.url, so it keeps the id from the last full navigation and
	// used to pull a fresh pick straight back to the old tailnet.
	function handlePopState() {
		const fromUrl = new URL(window.location.href).searchParams.get('tailnet');
		if (!fromUrl || fromUrl === get(selectedTailnetId)) return;
		if (!get(tailnets).some((tailnet) => tailnet.id === fromUrl)) return;
		urlTailnet = fromUrl;
		void selectTailnet(fromUrl);
	}

	function toggle() {
		open = !open;
		if (open) void refreshTailnetStatus();
	}

	async function pick(id: string) {
		open = false;
		await selectTailnet(id);
	}

	function handleWindowClick(event: MouseEvent) {
		if (open && !(event.target as Element).closest('.tailnet-switcher')) {
			open = false;
		}
	}
</script>

<svelte:window onclick={handleWindowClick} onpopstate={handlePopState} />

{#if $tailnets.length > 1 && selected}
	<div class="tailnet-switcher relative min-w-0 shrink">
		<button
			type="button"
			onclick={toggle}
			class="flex h-8 pointer-coarse:h-11 min-w-0 max-w-36 items-center gap-1.5 rounded-md border border-border bg-background px-2 text-sm hover:bg-secondary sm:h-9 sm:max-w-52"
			aria-haspopup="listbox"
			aria-expanded={open}
			aria-label="Tailnet"
			title={statusLabel}
		>
			<span
				class="h-1.5 w-1.5 shrink-0 rounded-full {selected.poller.lastError
					? 'bg-destructive'
					: flowsOff(selected)
					? 'bg-muted-foreground'
					: selected.poller.running
						? 'bg-node-private'
						: 'bg-muted-foreground'}"
			></span>
			<span class="truncate">{selected.displayName}</span>
			<ChevronDown class="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
		</button>

		{#if open}
			<div
				class="absolute top-full left-0 z-50 mt-1 w-64 max-w-[calc(100vw-1rem)] rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-xl"
				role="listbox"
				aria-label="Tailnets"
			>
				{#each $tailnets as tailnet (tailnet.id)}
					{@const subtitle = tailnetSubtitle(tailnet)}
					<button
						type="button"
						role="option"
						aria-selected={tailnet.id === selected.id}
						onclick={() => pick(tailnet.id)}
						class="flex w-full flex-col items-start gap-0.5 rounded-md px-2 py-1.5 text-left text-sm hover:bg-secondary pointer-coarse:min-h-11 pointer-coarse:justify-center"
						class:bg-secondary={tailnet.id === selected.id}
					>
						<span class="truncate">{tailnet.displayName}</span>
						{#if subtitle}
							<span class="text-[11px] text-muted-foreground">{subtitle}</span>
						{/if}
						{#if tailnet.poller.lastError}
							<span class="text-[11px] text-destructive">{tailnet.poller.lastError}</span>
						{:else if flowsOff(tailnet)}
							<span class="rounded bg-secondary px-1.5 text-[11px] font-medium text-muted-foreground">{offLabel}</span>
						{:else if tailnet.id === selected.id}
							<span class="text-[11px] text-muted-foreground">
								{tailnet.poller.running ? 'Poller running' : 'Poller stopped'}
							</span>
						{/if}
					</button>
				{/each}
			</div>
		{/if}
	</div>
{:else if $tailnets.length === 1 && $tailnets[0].tailnet}
	<!-- One tailnet with a display name: nothing to switch, but say which it is. -->
	<span
		class="max-w-36 truncate px-1 text-sm text-muted-foreground sm:max-w-52"
		title={tailnetSubtitle($tailnets[0])}
		data-testid="single-tailnet"
	>{$tailnets[0].displayName}</span>
{/if}
