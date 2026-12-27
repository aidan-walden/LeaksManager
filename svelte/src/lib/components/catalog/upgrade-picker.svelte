<script lang="ts">
	import XIcon from '@lucide/svelte/icons/x';
	import Badge from '$lib/components/ui/badge/badge.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Checkbox } from '$lib/components/ui/checkbox/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import { Skeleton } from '$lib/components/ui/skeleton/index.js';
	import { formatAge, plural } from '$lib/features/catalog/format';
	import {
		candidateLabel,
		describeClaim,
		describeDownloads,
		describeFile,
		describeNoCandidates
	} from '$lib/features/upgrades/format';
	import type { UpgradePicker } from '$lib/features/upgrades/upgrade-picker.svelte';
	import type { UpgradeCandidate } from '$lib/ipc';
	import { cn, toAssetUrl } from '$lib/utils';

	let { picker, defaultThumbnail }: { picker: UpgradePicker; defaultThumbnail: string } = $props();

	const ROWS = 50;
	let rows = $state(ROWS);

	const list = $derived(picker.list);
	const selectedCount = $derived(picker.selectedShown.length);
	const allLabel = $derived(
		`Select all ${plural(picker.selectable.length, picker.search.trim() ? 'matching song' : 'song')}`
	);
</script>

{#snippet row(song: UpgradeCandidate)}
	{@const isDone = song.state === 'done'}
	{@const label = candidateLabel(song)}
	<li>
		<Label
			class={cn(
				'flex items-center gap-3 px-4 py-2 font-normal',
				!isDone && 'cursor-pointer hover:bg-accent/50'
			)}
		>
			<Checkbox
				checked={!isDone && picker.selected.has(song.songId)}
				disabled={isDone}
				onCheckedChange={(on) => picker.toggle(song.songId, on)}
				aria-label={`Compare ${song.title}`}
			/>
			<img
				src={toAssetUrl(song.artworkPath) || defaultThumbnail}
				alt=""
				loading="lazy"
				class={cn('size-10 shrink-0 rounded object-cover', isDone && 'opacity-60')}
			/>
			<span class="flex min-w-0 flex-1 flex-col gap-1">
				<span class="flex flex-wrap items-center gap-2">
					<span class={cn('font-medium break-words', isDone && 'text-muted-foreground')}>
						{song.title}
					</span>
					{#if label}
						<Badge variant={isDone ? 'outline' : 'secondary'}>{label}</Badge>
					{/if}
					{#if !song.certain}
						<Badge variant="outline">May be another song</Badge>
					{/if}
				</span>
				<span class="truncate text-xs text-muted-foreground">
					{[song.artist, song.album].filter(Boolean).join(' · ')}
				</span>
				<span class="text-xs leading-normal break-words text-muted-foreground">
					Yours: {describeFile(song.yours)}. Sheet: {describeClaim(song)}
				</span>
			</span>
			{#if !isDone}
				<span class="shrink-0 text-xs text-muted-foreground">
					{song.files > 0 ? describeDownloads(song.files) : 'Only in the browser'}
				</span>
			{/if}
		</Label>
	</li>
{/snippet}

<section class="rounded border text-sm" aria-label="Choose songs to compare">
	<div class="flex items-start gap-4 p-4 pb-0">
		<div class="flex-1">
			<h2 class="font-medium">Choose songs to compare</h2>
			<p class="text-xs text-muted-foreground">
				Your sheets list a file for these songs that may be better. Nothing is downloaded until you
				start.
				{#if list?.fetchedAt}
					The oldest copy of a sheet is from {formatAge(list.fetchedAt)}.
				{/if}
			</p>
		</div>
		<Button
			variant="ghost"
			size="icon"
			class="size-8"
			aria-label="Close the list of songs"
			onclick={picker.close}
		>
			<XIcon />
		</Button>
	</div>
	{#if picker.hasFailed && !list}
		<div class="flex flex-col items-center gap-3 p-8">
			<p class="text-muted-foreground">The songs couldn't be loaded.</p>
			<Button variant="outline" size="sm" onclick={() => picker.load()}>Try again</Button>
		</div>
	{:else if !list}
		<div class="flex flex-col gap-2 p-4" aria-busy="true" aria-label="Loading">
			{#each { length: 5 }, i (i)}
				<Skeleton class="h-14 w-full" />
			{/each}
		</div>
	{:else if list.songs.length === 0}
		<p class="p-8 text-center text-muted-foreground">{describeNoCandidates(list)}</p>
	{:else}
		<div class="sticky top-0 z-10 flex flex-col gap-3 border-b bg-background px-4 py-3">
			<div class="flex flex-wrap items-center gap-x-4 gap-y-2">
				<Input
					type="search"
					class="h-8 w-56"
					placeholder="Search songs, artists..."
					aria-label="Search the songs to compare"
					value={picker.search}
					oninput={(event) => {
						picker.search = event.currentTarget.value;
						rows = ROWS;
					}}
				/>
				{#if picker.doneCount > 0}
					<Label class="font-normal">
						<Checkbox bind:checked={picker.hideDone} />
						Hide {plural(picker.doneCount, 'song')} up to date
					</Label>
				{/if}
			</div>
			<div class="flex min-h-8 flex-wrap items-center gap-x-4 gap-y-2">
				<Label class="font-normal">
					<Checkbox
						checked={selectedCount > 0 && selectedCount === picker.selectable.length}
						indeterminate={selectedCount > 0 && selectedCount < picker.selectable.length}
						disabled={picker.selectable.length === 0}
						onCheckedChange={(on) => picker.toggleShown(on)}
					/>
					{allLabel}
				</Label>
				<div class="ml-auto flex flex-wrap items-center gap-2">
					{#if picker.chosen.length > 0}
						<span class="text-muted-foreground" aria-live="polite">
							{picker.chosen.length.toLocaleString('en')} selected.
							{describeDownloads(picker.files)}{picker.files > 0 ? ' to download' : ''}
						</span>
						<Button variant="ghost" size="sm" onclick={picker.clear}>Clear selection</Button>
					{/if}
					<Button size="sm" disabled={!picker.canStart} onclick={picker.start}>
						Compare selected
					</Button>
				</div>
			</div>
		</div>
		{#if picker.shown.length === 0}
			<p class="p-8 text-center text-muted-foreground">
				{#if !picker.search.trim()}
					All songs are up to date.
				{:else if picker.hidesAll}
					The songs that match this search are up to date.
				{:else}
					No songs match this search.
				{/if}
			</p>
		{:else}
			<ul class="divide-y">
				{#each picker.shown.slice(0, rows) as song (song.songId)}
					{@render row(song)}
				{/each}
			</ul>
		{/if}
		{#if picker.shown.length > rows}
			<div class="flex justify-center border-t p-3">
				<Button variant="outline" size="sm" onclick={() => (rows += ROWS)}>
					Show more ({(picker.shown.length - rows).toLocaleString('en')})
				</Button>
			</div>
		{/if}
	{/if}
</section>
