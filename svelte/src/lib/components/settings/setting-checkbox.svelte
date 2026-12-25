<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Checkbox } from '$lib/components/ui/checkbox/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import * as Tooltip from '$lib/components/ui/tooltip/index.js';

	let {
		id,
		label,
		description,
		tooltip,
		disabled = false,
		checked = $bindable(),
		children
	}: {
		id: string;
		label: string;
		description: string;
		tooltip?: string;
		disabled?: boolean;
		checked: boolean;
		/** A control that finishes the label's sentence. */
		children?: Snippet;
	} = $props();
</script>

<div class="grid gap-1.5">
	<div class="ml-8 flex min-h-8 flex-wrap items-center gap-2">
		<Tooltip.Provider>
			<Tooltip.Root disabled={!tooltip}>
				<Tooltip.Trigger>
					{#snippet child({ props })}
						<div class="-ml-8 flex items-center gap-4" {...props}>
							<Checkbox {id} bind:checked {disabled} aria-describedby="{id}-description" />
							<Label for={id} class="leading-snug">{label}</Label>
						</div>
					{/snippet}
				</Tooltip.Trigger>
				<Tooltip.Content side="top">{tooltip}</Tooltip.Content>
			</Tooltip.Root>
		</Tooltip.Provider>
		{@render children?.()}
	</div>
	<p id="{id}-description" class="ml-8 text-sm text-muted-foreground">{description}</p>
</div>
