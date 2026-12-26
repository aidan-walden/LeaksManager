<script lang="ts">
	import * as AlertDialog from '$lib/components/ui/alert-dialog/index.js';
	import { upgradeWarnings } from '$lib/features/upgrades/format';
	import type { Upgrade } from '$lib/ipc';

	let {
		upgrades,
		onConfirm,
		onClose
	}: {
		upgrades: Upgrade[];
		onConfirm: (upgrades: Upgrade[]) => void;
		onClose: () => void;
	} = $props();

	const warnings = $derived(upgradeWarnings(upgrades));
</script>

<AlertDialog.Root open={true} onOpenChange={(open) => !open && onClose()}>
	<AlertDialog.Content>
		<AlertDialog.Header>
			<AlertDialog.Title>
				{upgrades.length === 1
					? `Upgrade “${upgrades[0].title}”?`
					: `Upgrade ${upgrades.length.toLocaleString('en')} songs?`}
			</AlertDialog.Title>
			<AlertDialog.Description>
				Only the audio changes. You can undo this for as long as the old file is there.
			</AlertDialog.Description>
		</AlertDialog.Header>
		{#if upgrades.length > 1}
			<p class="text-sm">
				The app judged these by comparing the audio and can be wrong, so it’s worth listening to a
				few first.
			</p>
		{/if}
		{#if warnings.length > 0}
			<ul class="list-disc space-y-2 pl-5 text-sm">
				{#each warnings as warning (warning)}
					<li>{warning}</li>
				{/each}
			</ul>
		{/if}
		<AlertDialog.Footer>
			<AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
			<AlertDialog.Action
				onclick={() => {
					onConfirm(upgrades);
					onClose();
				}}
			>
				Upgrade
			</AlertDialog.Action>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
