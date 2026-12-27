<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import HeadphonesIcon from '@lucide/svelte/icons/headphones';
	import InfoIcon from '@lucide/svelte/icons/info';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import XIcon from '@lucide/svelte/icons/x';
	import UpgradePlayer from '$lib/components/catalog/upgrade-player.svelte';
	import Badge from '$lib/components/ui/badge/badge.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Checkbox } from '$lib/components/ui/checkbox/index.js';
	import { certaintyLabels, describeFile, isConverted } from '$lib/features/upgrades/format';
	import { canApply } from '$lib/features/upgrades/upgrades-controller.svelte';
	import type { Upgrade } from '$lib/ipc';
	import { toAssetUrl } from '$lib/utils';

	let {
		upgrade,
		defaultThumbnail,
		busy,
		selected,
		listening,
		onSelect,
		onListen,
		onUpgrade,
		onDismiss,
		onUseFile
	}: {
		upgrade: Upgrade;
		defaultThumbnail: string;
		busy: boolean;
		selected: boolean;
		listening: boolean;
		onSelect: (on: boolean) => void;
		onListen: (on: boolean) => void;
		onUpgrade: () => void;
		onDismiss: () => void;
		onUseFile: (file: File) => void;
	} = $props();

	let fileInput = $state<HTMLInputElement>();
	const theirs = $derived(
		describeFile(upgrade.theirs) + (isConverted(upgrade) ? ' (saved as ALAC)' : '')
	);
</script>

{#snippet points(Icon: typeof CheckIcon, name: string, texts: string[], className: string)}
	{#each texts as text (text)}
		<li class={['flex items-start gap-2', className]}>
			<Icon class="mt-0.5 size-4 shrink-0" aria-label={name} />
			<span>{text}</span>
		</li>
	{/each}
{/snippet}

<li class="flex flex-col gap-3 p-4 text-sm">
	<div class="flex items-start gap-3">
		<Checkbox
			class="mt-3.5"
			checked={selected}
			disabled={!canApply(upgrade) || upgrade.decision !== null || busy}
			onCheckedChange={(on) => onSelect(on === true)}
			aria-label={`Select ${upgrade.title}`}
			title={upgrade.decision
				? 'Each file is better in some way, so choose for this song by itself'
				: undefined}
		/>
		<img
			src={toAssetUrl(upgrade.artworkPath) ?? defaultThumbnail}
			alt=""
			class="size-11 shrink-0 rounded object-cover"
		/>
		<div class="flex min-w-0 flex-1 flex-col gap-2">
			<div>
				<div class="flex items-center gap-2">
					<p class="truncate font-medium">{upgrade.title}</p>
					<Badge variant={upgrade.certainty === 'confirmed' ? 'default' : 'outline'}>
						{certaintyLabels[upgrade.certainty]}
					</Badge>
				</div>
				<p class="truncate text-xs text-muted-foreground">
					{upgrade.artist}
				</p>
			</div>
			<ul class="flex flex-col gap-1">
				{@render points(CheckIcon, 'Better:', upgrade.reasons, '')}
				{@render points(MinusIcon, 'Worse:', upgrade.drawbacks, 'text-destructive')}
				{@render points(InfoIcon, 'Note:', upgrade.notes, 'text-muted-foreground')}
			</ul>
			<p class="text-xs text-muted-foreground">
				Yours: {describeFile(upgrade.yours)}. New: {theirs
					? `${theirs}, `
					: ''}“{upgrade.sheetTitle}” in {upgrade.sheetName},
				<a class="underline" href={upgrade.url} target="_blank">{upgrade.host}</a>
			</p>
		</div>
		<div class="flex shrink-0 items-center gap-2">
			{#if canApply(upgrade)}
				<Button
					variant="outline"
					size="sm"
					aria-expanded={listening}
					aria-label={`Listen to both versions of ${upgrade.title}`}
					onclick={() => onListen(!listening)}
				>
					<HeadphonesIcon />
					Listen
				</Button>
				<Button
					size="sm"
					variant={upgrade.certainty === 'confirmed' ? 'default' : 'outline'}
					disabled={busy}
					aria-label={`Upgrade ${upgrade.title}`}
					onclick={onUpgrade}
				>
					Upgrade
				</Button>
			{:else}
				<Button variant="outline" size="sm" href={upgrade.url} target="_blank">
					Open in browser
				</Button>
				<Button variant="outline" size="sm" disabled={busy} onclick={() => fileInput?.click()}>
					Use downloaded file
				</Button>
				<input
					bind:this={fileInput}
					type="file"
					accept="audio/*,.m4a,.flac,.opus"
					class="hidden"
					aria-label={`Downloaded file for ${upgrade.title}`}
					onchange={({ currentTarget }) => {
						const file = currentTarget.files?.[0];
						currentTarget.value = '';
						if (file) onUseFile(file);
					}}
				/>
			{/if}
			<Button
				variant="ghost"
				size="icon"
				class="size-8"
				disabled={busy}
				title="Dismiss for good"
				aria-label={`Dismiss the upgrade of ${upgrade.title}`}
				onclick={onDismiss}
			>
				<XIcon />
			</Button>
		</div>
	</div>
	{#if listening && upgrade.yours.path && upgrade.theirs.path}
		{#key upgrade.theirs.path}
			<UpgradePlayer
				yours={upgrade.yours.path}
				theirs={upgrade.theirs.path}
				offset={upgrade.offset}
				class="sm:ml-7"
			/>
		{/key}
	{/if}
</li>
