<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import HeadphonesIcon from '@lucide/svelte/icons/headphones';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import UpgradePlayer from '$lib/components/catalog/upgrade-player.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import * as Dialog from '$lib/components/ui/dialog/index.js';
	import { describeFile, upgradeEffects } from '$lib/features/upgrades/format';
	import type { Upgrade } from '$lib/ipc';

	let {
		upgrade,
		state: offerState,
		position,
		total,
		busy,
		onKeep,
		onUse,
		onLater,
		onShowChange,
		onNext,
		onClose
	}: {
		upgrade: Upgrade;
		// Whether the offer is still what the dialog shows.
		state: 'current' | 'changed' | 'gone';
		position: number;
		total: number;
		busy: boolean;
		onKeep: () => void;
		onUse: () => void;
		onLater: () => void;
		onShowChange: () => void;
		onNext: () => void;
		onClose: () => void;
	} = $props();

	const names = { yours: 'Your copy', theirs: 'The sheet’s file' };

	let title = $state<HTMLElement | null>(null);
	let player = $state<UpgradePlayer>();
	const id = $derived(upgrade.id);
	const effects = $derived(upgradeEffects([upgrade]));

	// The focus starts on the title, for each song. So Enter answers nothing by accident.
	$effect(() => {
		void id;
		title?.focus();
	});

	// The second click of a double click must not answer for the next song.
	const once = (answer: () => void) => (event: MouseEvent) => {
		if (event.detail < 2) answer();
	};
</script>

{#snippet file(side: 'yours' | 'theirs')}
	<section class="flex flex-col gap-2 rounded border p-3" aria-label={names[side]}>
		<div>
			<h3 class="font-medium">{names[side]}</h3>
			<p class="text-xs text-muted-foreground">{describeFile(upgrade[side])}</p>
		</div>
		<ul class="flex flex-1 flex-col gap-1">
			{#each upgrade.decision?.[side].pluses ?? [] as text (text)}
				<li class="flex items-start gap-2">
					<CheckIcon class="mt-0.5 size-4 shrink-0" aria-label="Better:" />
					<span>{text}</span>
				</li>
			{/each}
			{#each upgrade.decision?.[side].minuses ?? [] as text (text)}
				<li class="flex items-start gap-2 text-destructive">
					<MinusIcon class="mt-0.5 size-4 shrink-0" aria-label="Worse:" />
					<span>{text}</span>
				</li>
			{/each}
		</ul>
		{#each upgrade.decision?.extras ?? [] as extra (extra.label + extra.inTheirs)}
			{#if extra.inTheirs === (side === 'theirs')}
				<Button
					variant="outline"
					size="sm"
					class="h-auto min-h-8 justify-start text-left whitespace-normal"
					onclick={() => player?.listen(side, extra.at)}
				>
					<HeadphonesIcon />
					{extra.label}
				</Button>
			{/if}
		{/each}
	</section>
{/snippet}

<Dialog.Root bind:open={() => true, (open) => !open && onClose()}>
	<Dialog.Content
		class="flex max-h-[calc(100dvh-2rem)] flex-col sm:max-w-2xl"
		onOpenAutoFocus={(event) => {
			event.preventDefault();
			title?.focus();
		}}
	>
		<Dialog.Header class="pr-6 text-left">
			<Dialog.Title bind:ref={title} tabindex={-1} class="leading-snug outline-none">
				Which file of “{upgrade.title}” do you want?
			</Dialog.Title>
			<Dialog.Description>
				{[total > 1 && `${position} of ${total}`, upgrade.artist].filter(Boolean).join(' · ')}
			</Dialog.Description>
		</Dialog.Header>
		<div class="-mx-6 flex min-h-0 flex-col gap-4 overflow-y-auto px-6 text-sm">
			{#if offerState !== 'current'}
				<p class="rounded border border-destructive p-3" role="alert">
					{offerState === 'gone'
						? 'There is nothing to choose here any more, because the song or the sheet changed.'
						: 'This changed in the meantime, so look at it again before you choose.'}
				</p>
			{:else}
				<p>Each file is better in some way. Listen to both, then choose.</p>
			{/if}
			<div class="grid gap-3 sm:grid-cols-2">
				{@render file('yours')}
				{@render file('theirs')}
			</div>
			{#if upgrade.yours.path && upgrade.theirs.path}
				{#key `${upgrade.id} ${upgrade.theirs.path}`}
					<UpgradePlayer
						bind:this={player}
						yours={upgrade.yours.path}
						theirs={upgrade.theirs.path}
						offset={upgrade.offset}
						names={{ yours: 'Your copy', theirs: 'Sheet’s file' }}
						class="flex-wrap"
					/>
				{/key}
			{/if}
			<div class="text-xs text-muted-foreground">
				<p>
					If you use the sheet’s file, only the audio changes. You can undo it for as long as the
					old file is there.
				</p>
				{#if effects.length > 0}
					<ul class="mt-2 list-disc space-y-1 pl-5 text-foreground">
						{#each effects as effect (effect)}
							<li>{effect}</li>
						{/each}
					</ul>
				{/if}
			</div>
		</div>
		<Dialog.Footer class="flex-row flex-wrap justify-end">
			{#if offerState === 'gone'}
				<Button variant="outline" onclick={once(onNext)}>
					{position < total ? 'Next song' : 'Close'}
				</Button>
			{:else if offerState === 'changed'}
				<Button variant="outline" onclick={once(onShowChange)}>Show it as it is now</Button>
			{:else}
				<Button variant="ghost" class="mr-auto" disabled={busy} onclick={once(onLater)}>
					Decide later
				</Button>
				<Button variant="outline" disabled={busy} onclick={once(onKeep)}>Keep mine</Button>
				<Button variant="outline" disabled={busy} onclick={once(onUse)}>Use the sheet’s file</Button
				>
			{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
