<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import SongRowActions from '$lib/components/features/song-row-actions.svelte';
	import Badge from '$lib/components/ui/badge/badge.svelte';
	import * as Table from '$lib/components/ui/table/index.js';
	import { fileFormat } from '$lib/features/library/library-view';
	import { formatTime } from '$lib/features/upgrades/format';
	import type { SongReadable } from '$lib/ipc';
	import { cn, toAssetUrl } from '$lib/utils';

	let {
		song,
		inAlbum,
		onDelete
	}: {
		song: SongReadable;
		// Whether the list is an album, which then shows track numbers instead of the album.
		inAlbum: boolean;
		onDelete: (id: number) => Promise<void>;
	} = $props();

	let expanded = $state(false);

	const format = $derived(fileFormat(song.filepath));
	const artwork = $derived(toAssetUrl(song.artworkPath ?? song.album?.artworkPath));
	const facts = $derived(
		[
			['Track', inAlbum ? null : song.trackNumber],
			['Year', song.year ?? song.album?.year],
			['Genre', song.genre ?? song.album?.genre],
			['Added', new Date(song.createdAt * 1000).toLocaleDateString('en', { dateStyle: 'medium' })]
		].filter(([, value]) => value)
	);
</script>

<Table.Row>
	{#if inAlbum}
		<Table.Cell class="w-10 text-right align-top text-muted-foreground tabular-nums">
			{song.trackNumber || ''}
		</Table.Cell>
	{/if}
	<Table.Cell class="max-w-0 min-w-0 align-top whitespace-normal">
		<button
			type="button"
			class="flex w-full items-start gap-1 text-left"
			aria-expanded={expanded}
			onclick={() => (expanded = !expanded)}
		>
			<ChevronRightIcon
				class={cn('mt-0.5 size-4 shrink-0 text-muted-foreground', expanded && 'rotate-90')}
			/>
			<span class="min-w-0">
				<span class="font-medium break-words">{song.name}</span>
				<span class="block text-xs break-words text-muted-foreground">
					{song.artist || 'Unknown artist'}
					{#if song.producers.length > 0}
						· prod. {song.producers.map((producer) => producer.name).join(', ')}
					{/if}
				</span>
				{#if !inAlbum && song.album}
					<span class="block text-xs break-words text-muted-foreground">{song.album.name}</span>
				{/if}
			</span>
		</button>
		{#if expanded}
			<div class="mt-2 ml-5 flex items-start gap-3 text-xs">
				{#if artwork}
					<img
						src={artwork}
						alt={`Artwork of ${song.name}`}
						class="size-20 shrink-0 rounded object-cover"
					/>
				{/if}
				<div class="flex min-w-0 flex-col gap-1">
					{#each facts as [label, value] (label)}
						<p class="break-words"><span class="text-muted-foreground">{label}:</span> {value}</p>
					{/each}
				</div>
			</div>
		{/if}
	</Table.Cell>
	<Table.Cell class="w-14 align-top text-muted-foreground">
		{song.duration ? formatTime(song.duration) : ''}
	</Table.Cell>
	<Table.Cell class="w-20 align-top">
		{#if format}<Badge variant="outline">{format}</Badge>{/if}
	</Table.Cell>
	<Table.Cell class="w-12 text-right align-top [&_button]:-my-1.5">
		<SongRowActions {song} {onDelete} />
	</Table.Cell>
</Table.Row>
