<script lang="ts">
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import { onMount } from 'svelte';
	import ConfirmDialog from '$lib/components/catalog/confirm-dialog.svelte';
	import UpgradeChoiceDialog from '$lib/components/catalog/upgrade-choice-dialog.svelte';
	import UpgradeConfirmDialog from '$lib/components/catalog/upgrade-confirm-dialog.svelte';
	import UpgradePicker from '$lib/components/catalog/upgrade-picker.svelte';
	import UpgradeRow from '$lib/components/catalog/upgrade-row.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Progress } from '$lib/components/ui/progress/index.js';
	import { formatMegabytes, plural } from '$lib/features/catalog/format';
	import { containScroll } from '$lib/features/catalog/own-scroll';
	import { describeCheck, describeResult } from '$lib/features/upgrades/format';
	import type { UpgradesController } from '$lib/features/upgrades/upgrades-controller.svelte';
	import type { Upgrade } from '$lib/ipc';

	let {
		upgrades,
		hasSheets,
		defaultThumbnail
	}: { upgrades: UpgradesController; hasSheets: boolean; defaultThumbnail: string } = $props();

	const ROWS = 50;

	let shown = $state(ROWS);
	let listeningTo = $state<number | null>(null);
	let confirming = $state.raw<Upgrade[] | null>(null);
	let confirmingDelete = $state(false);

	const list = $derived(upgrades.list?.upgrades ?? []);
	const replaced = $derived(upgrades.list?.replaced);
	const check = $derived(upgrades.check);
	// Two lists with checkboxes below each other would look like one, so only one is there.
	const isPicking = $derived(hasSheets && upgrades.picker.isOpen && !upgrades.isChecking);

	onMount(() => {
		upgrades.picker.refreshSoon();
		return upgrades.enter();
	});

	function choose(songs: Upgrade[]) {
		listeningTo = null;
		upgrades.choose(songs);
	}
</script>

<div class="flex flex-wrap items-center gap-2">
	<Button variant="ghost" onclick={() => (upgrades.isOpen = false)}>
		<ArrowLeftIcon />
		Catalog
	</Button>
	<h1 class="text-lg font-semibold">Upgrades</h1>
	<div class={['ml-auto flex items-center gap-2', isPicking && 'hidden']}>
		{#if upgrades.decisions.length > 0}
			<Button
				variant="outline"
				size="sm"
				disabled={upgrades.busy}
				title="Songs where each file is better in some way"
				onclick={() => choose(upgrades.decisions)}
			>
				Choose ({upgrades.decisions.length})
			</Button>
		{/if}
		{#if upgrades.chosen.length > 0}
			<Button
				variant="outline"
				disabled={upgrades.busy}
				onclick={() => (confirming = upgrades.chosen)}
			>
				Upgrade selected ({upgrades.chosen.length})
			</Button>
		{/if}
		{#if upgrades.confirmed.length > 0}
			<Button disabled={upgrades.busy} onclick={() => (confirming = upgrades.confirmed)}>
				Upgrade all marked “Better” ({upgrades.confirmed.length})
			</Button>
		{/if}
	</div>
</div>

<section class="flex flex-col gap-3 rounded border p-4 text-sm" aria-label="Check for upgrades">
	{#if check && upgrades.isChecking}
		<div class="flex items-center gap-4">
			<div class="min-w-0 flex-1" aria-live="polite">
				<p>{describeCheck(check)}</p>
				{#if check.title}
					<p class="truncate text-xs text-muted-foreground">{check.title}</p>
				{/if}
			</div>
			{#if check.state === 'waiting'}
				{#if check.chosen === 0}
					<Button variant="outline" size="sm" onclick={upgrades.chooseSongs}>Choose songs</Button>
				{/if}
				<Button size="sm" onclick={upgrades.continue}>Download and compare</Button>
			{:else if check.total > 0}
				<Progress
					value={(check.done / check.total) * 100}
					class="w-40"
					aria-label="Progress of the check"
				/>
			{/if}
			<Button variant="outline" size="sm" onclick={upgrades.cancel}>Cancel</Button>
		</div>
	{:else}
		<div class="flex items-center gap-4">
			<p class="flex-1 text-muted-foreground">
				{#if !hasSheets}
					To look for upgrades, add a source to the catalog first.
				{:else if check && (check.finished || check.chosen > 0)}
					{describeResult(check, list.length)}
				{:else}
					Looks in your sheets for better versions of your songs: a higher quality, a missing start
					or end, or no tag. An upgrade only changes a song's audio.
				{/if}
			</p>
			{#if hasSheets}
				{#if isPicking}
					{#if list.length > 0}
						<Button variant="outline" onclick={upgrades.picker.close}>
							Back to the upgrades ({list.length.toLocaleString('en')})
						</Button>
					{/if}
				{:else}
					<Button
						variant={check?.finished || list.length > 0 ? 'outline' : 'default'}
						onclick={upgrades.chooseSongs}
					>
						Choose songs{upgrades.picker.selected.size > 0
							? ` (${upgrades.picker.selected.size.toLocaleString('en')})`
							: ''}
					</Button>
				{/if}
				<Button variant="outline" onclick={upgrades.start}>Compare all</Button>
			{/if}
		</div>
	{/if}
	{#if check && check.failed > 0}
		<p class="text-xs text-muted-foreground">
			{plural(check.failed, 'file')} couldn't be checked. A later check tries again.
		</p>
	{/if}
	{#each check?.problems ?? [] as problem (problem)}
		<p class="text-xs text-destructive" role="alert">{problem}</p>
	{/each}
</section>

{#if isPicking}
	<UpgradePicker picker={upgrades.picker} {defaultThumbnail} />
{:else if list.length > 0}
	<h2 class="font-medium">
		{plural(list.length, 'upgrade')} found{upgrades.isChecking ? ' so far' : ''}
	</h2>
	<ul class="divide-y rounded border" aria-label="Upgrades found">
		{#each list.slice(0, shown) as upgrade (upgrade.id)}
			<UpgradeRow
				{upgrade}
				{defaultThumbnail}
				busy={upgrades.busy}
				selected={upgrades.selected.has(upgrade.id)}
				listening={listeningTo === upgrade.id}
				onSelect={(on) => upgrades.toggle(upgrade.id, on)}
				onListen={(on) => (listeningTo = on ? upgrade.id : null)}
				onUpgrade={() => (upgrade.decision ? choose([upgrade]) : (confirming = [upgrade]))}
				onDismiss={() => upgrades.dismiss(upgrade)}
				onUseFile={(file) => upgrades.useFile(upgrade, file)}
			/>
		{/each}
	</ul>
	{#if list.length > shown}
		<Button variant="outline" class="self-center" onclick={() => (shown += ROWS)}>
			Show more ({(list.length - shown).toLocaleString('en')})
		</Button>
	{/if}
{/if}

{#if replaced && (replaced.songs.length > 0 || replaced.files > 0)}
	<section class="rounded border text-sm" aria-label="Upgraded songs">
		<div class="flex items-center gap-4 p-4">
			<div class="flex-1">
				<h2 class="font-medium">Upgraded songs</h2>
				<p class="text-xs text-muted-foreground">
					{#if replaced.files > 0}
						The old files take up {formatMegabytes(replaced.bytes)}. You can undo an upgrade until
						you delete them.
					{:else}
						The old files are still in use by the Music app or the sync to iCloud.
					{/if}
				</p>
			</div>
			{#if replaced.files > 0}
				<Button
					variant="outline"
					size="sm"
					disabled={upgrades.busy}
					onclick={() => (confirmingDelete = true)}
				>
					Delete old files
				</Button>
			{/if}
		</div>
		{#if replaced.songs.length > 0}
			<ul {@attach containScroll} class="max-h-72 divide-y overflow-y-auto border-t">
				{#each replaced.songs as song (song.songId)}
					<li class="flex items-center gap-3 px-4 py-2">
						<div class="min-w-0 flex-1">
							<p class="truncate">{song.title}</p>
							<p class="truncate text-xs text-muted-foreground">{song.artist}</p>
						</div>
						<Button
							variant="ghost"
							size="sm"
							disabled={upgrades.busy}
							aria-label={`Undo the upgrade of ${song.title}`}
							onclick={() => upgrades.undo(song.songId)}
						>
							Undo upgrade
						</Button>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/if}

{#if confirming}
	<UpgradeConfirmDialog
		upgrades={confirming}
		onConfirm={(chosen) => {
			listeningTo = null;
			void upgrades.apply(chosen);
		}}
		onClose={() => (confirming = null)}
	/>
{/if}
{#if upgrades.choosing && upgrades.choice}
	<UpgradeChoiceDialog
		upgrade={upgrades.choice.upgrade}
		state={upgrades.choice.state}
		position={upgrades.choosing.at + 1}
		total={upgrades.choosing.ids.length}
		busy={upgrades.busy}
		onKeep={upgrades.keepMine}
		onUse={upgrades.useTheirs}
		onLater={upgrades.decideLater}
		onShowChange={upgrades.showChangedChoice}
		onNext={upgrades.nextChoice}
		onClose={upgrades.stopChoosing}
	/>
{/if}
<ConfirmDialog
	bind:open={confirmingDelete}
	title="Delete the old files?"
	description="These upgrades can't be undone after that. The songs keep their new files."
	confirmLabel="Delete"
	onConfirm={() => upgrades.deleteOldFiles()}
/>
