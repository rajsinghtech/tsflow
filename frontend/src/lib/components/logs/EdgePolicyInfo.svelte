<script lang="ts">
	import { Shield, ExternalLink } from 'lucide-svelte';
	import { uiStore } from '#lib/stores/ui-store';
	import { filteredNodes, filteredEdges } from '#lib/stores/network-store';
	import { ensurePolicyLoaded, policyGraph } from '#lib/stores/policy-store';
	import {
		evaluatePolicyForLink,
		policyGraphHref,
		policyModel,
		type PolicyEvaluation,
		type PolicyRuleMatch
	} from '#lib/stores/policy-traffic-store';
	import PartialResultNotice from '#lib/components/policy/PartialResultNotice.svelte';

	const selectedEdge = $derived.by(() => {
		const edgeId = $uiStore.selectedEdgeId;
		if (!edgeId) return null;
		return $filteredEdges.find((e) => e.id === edgeId) ?? null;
	});

	const srcNode = $derived.by(() => {
		if (!selectedEdge) return null;
		return $filteredNodes.find((n) => n.id === selectedEdge.source) ?? null;
	});

	const dstNode = $derived.by(() => {
		if (!selectedEdge) return null;
		return $filteredNodes.find((n) => n.id === selectedEdge.target) ?? null;
	});

	// The policy loads on the first selected connection, not at startup.
	$effect(() => {
		if (selectedEdge && !$policyGraph) ensurePolicyLoaded();
	});

	const evaluation = $derived.by((): PolicyEvaluation | null => {
		if (!selectedEdge || !srcNode || !dstNode || !$policyModel) return null;
		return evaluatePolicyForLink(selectedEdge, srcNode, dstNode);
	});
	const policyMatches = $derived(evaluation?.matches ?? []);
	const unevaluated = $derived(evaluation?.unevaluated ?? []);

	const graphHref = $derived(
		selectedEdge && srcNode && dstNode ? policyGraphHref(selectedEdge, srcNode, dstNode, evaluation) : null
	);

	function portsLabel(match: PolicyRuleMatch): string {
		if (match.appOnly) return 'app capabilities only';
		const ip = match.meta?.ip ?? [];
		if (ip.length) {
			if (ip.includes('*')) return 'all ports';
			const list = ip.join(', ');
			if (ip.every((spec) => /^[\d-]+$/.test(spec))) return `${ip.length === 1 && !ip[0].includes('-') ? 'port' : 'ports'} ${list}`;
			return list;
		}
		if (match.meta?.ports?.length) return `${match.meta.proto ?? ''}:${match.meta.ports.join(',')}`;
		return '';
	}

	const edgeTypeColor: Record<string, string> = {
		grant: '#0d9488',
		acl: '#0284c7',
		ssh: '#b45309'
	};
</script>

{#if selectedEdge && $policyGraph}
	<div class="border-t border-border bg-card px-4 py-2">
		<div class="flex items-center justify-between">
			<div class="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
				<Shield class="h-3.5 w-3.5" />
				Policy Rules
			</div>
			{#if graphHref}
				<a
					href={graphHref}
					class="flex items-center gap-1 text-[10px] text-primary hover:underline"
				>
					View in Policy Graph
					<ExternalLink class="h-3 w-3" />
				</a>
			{/if}
		</div>

		{#if evaluation?.notApplicable}
			<div class="mt-1 text-xs text-muted-foreground/60">{evaluation.notApplicable}</div>
		{:else if policyMatches.length > 0}
			<div class="mt-1.5 space-y-1">
				{#each policyMatches.slice(0, 5) as match}
					<div class="flex flex-wrap items-center gap-x-2 gap-y-0.5 rounded bg-secondary/50 px-2 py-1 text-xs">
						<span
							class="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
							style="color: {edgeTypeColor[match.edgeType] ?? 'var(--color-edge-relation)'}; background: color-mix(in srgb, {edgeTypeColor[match.edgeType] ?? 'var(--color-edge-relation)'} 15%, transparent)"
						>
							{match.edgeType}
						</span>
						<span class="truncate text-muted-foreground">
							{match.source} → {match.target}
						</span>
						{#if portsLabel(match)}
							<span class="text-muted-foreground">
								{portsLabel(match)}
							</span>
						{/if}
						{#if match.ruleIndex >= 0 && match.meta?.ruleRef}
							<span class="font-mono text-[10px] text-muted-foreground" title="Position in the policy file">
								{match.meta.ruleRef.section}[{match.ruleIndex}]
							</span>
						{/if}
						{#if match.isDefault}
							<span class="text-[10px] text-muted-foreground/60">default policy: no acls or grants section</span>
						{/if}
						{#each match.conditions as condition}
							<span
								class="rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] text-amber-800 dark:text-amber-300"
								title="This condition is not checked against flow data"
							>{condition}</span>
						{/each}
					</div>
					{#if match.meta?.app && typeof match.meta.app === 'object'}
						<div class="ml-7 flex flex-wrap gap-1">
							{#each Object.entries(match.meta.app) as [cap, vals]}
								<span class="rounded bg-amber-500/15 px-1.5 py-0.5 text-[9px] text-amber-400" title={JSON.stringify(vals, null, 2)}>
									{cap.replace('tailscale.com/cap/', '').replace(/^.*\/cap\//, '')}
								</span>
							{/each}
						</div>
					{/if}
				{/each}
				{#if policyMatches.length > 5}
					<div class="text-[10px] text-muted-foreground">+{policyMatches.length - 5} more rules</div>
				{/if}
			</div>
		{:else if unevaluated.length === 0}
			<div class="mt-1 text-xs text-muted-foreground/60">No matching policy rules found for this traffic.</div>
		{:else}
			<div class="mt-1 text-xs text-muted-foreground/60">No confirmed policy rule matches this traffic.</div>
		{/if}
		<PartialResultNotice items={unevaluated} />
	</div>
{/if}
