<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import Badge from '$lib/components/ui/badge/badge.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Checkbox } from '$lib/components/ui/checkbox/index.js';
	import * as Table from '$lib/components/ui/table/index.js';
	import { isActive } from '$lib/features/catalog/catalog-controller.svelte';
	import { progressOf, songState } from '$lib/features/catalog/format';
	import type { CatalogDownload, CatalogSong } from '$lib/ipc';
	import { cn } from '$lib/utils';

	let {
		song,
		download,
		showAlbum,
		selected,
		onSelect,
		onDownload
	}: {
		song: CatalogSong;
		download: CatalogDownload | undefined;
		showAlbum: boolean;
		selected: boolean;
		onSelect: (selected: boolean) => void;
		onDownload: () => void;
	} = $props();

	let expanded = $state(false);

	const title = $derived(song.title || 'Unknown title');
	const downloading = $derived(download !== undefined && isActive(download));
	const status = $derived(songState(song));
	const downloadLabel = $derived(download?.status === 'failed' ? 'Try again' : 'Download');
	const progress = $derived(download ? progressOf(download) : null);
	const activity = $derived.by(() => {
		if (!download || !downloading) return '';
		if (download.status === 'queued') return 'Waiting';
		if (download.status === 'needsArtists') return 'Needs artists';
		if (download.status === 'importing') return 'Adding';
		return progress === null ? 'Downloading' : `${Math.round(progress)}%`;
	});
	const facts = $derived(
		[
			['Section', song.section],
			['Also known as', song.altTitles.join(', ')],
			['Engineers', song.engineers.join(', ')],
			['Recorded', song.recordedDate],
			['Surfaced', song.surfacedDate]
		].filter(([, value]) => value)
	);
</script>

<Table.Row data-state={selected ? 'selected' : undefined}>
	<Table.Cell class="w-8 align-top">
		<Checkbox
			class="mt-0.5"
			checked={selected}
			onCheckedChange={onSelect}
			disabled={status !== 'downloadable' || downloading}
			aria-label={`Select ${title}`}
		/>
	</Table.Cell>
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
				<span class={['font-medium break-words', !song.title && 'text-muted-foreground italic']}>
					{title}
				</span>
				{#each song.markers as marker, i (i)}
					<span class="ml-1 text-xs text-muted-foreground">{marker}</span>
				{/each}
				<span class="block text-xs break-words text-muted-foreground">
					{song.artists.join(', ') || ['Unknown artist', ...song.features].join(', ')}
					{#if song.producers.length > 0}
						· prod. {song.producers.join(', ')}
					{/if}
				</span>
				{#if showAlbum && song.albumName}
					<span class="block text-xs text-muted-foreground">{song.albumName}</span>
				{/if}
			</span>
		</button>
		{#if expanded}
			<div class="mt-2 ml-5 flex flex-col gap-1 text-xs">
				{#if song.notes}
					<p class="break-words whitespace-pre-line">{song.notes}</p>
				{/if}
				{#each facts as [label, value] (label)}
					<p><span class="text-muted-foreground">{label}:</span> {value}</p>
				{/each}
				{#each song.links as link (link.url)}
					<a
						href={link.url}
						target="_blank"
						rel="noreferrer"
						class="self-start underline underline-offset-2"
					>
						Open {link.host} in browser
					</a>
				{/each}
			</div>
		{/if}
		{#if download?.status === 'failed'}
			<p class="mt-1 ml-5 text-xs text-destructive">{download.error}</p>
		{/if}
	</Table.Cell>
	<Table.Cell class="w-14 align-top text-muted-foreground">{song.length}</Table.Cell>
	<Table.Cell class="w-44 align-top whitespace-normal">
		<div class="flex flex-wrap gap-1">
			{#each new Set([song.type, song.quality, song.availability].filter(Boolean)) as value (value)}
				<Badge variant="outline" class="max-w-40"><span class="truncate">{value}</span></Badge>
			{/each}
		</div>
	</Table.Cell>
	<Table.Cell class="w-36 text-right align-top">
		{#if downloading}
			<span class="text-xs text-muted-foreground">{activity}</span>
		{:else if status === 'inLibrary'}
			<span class="inline-flex items-center gap-1 text-xs text-muted-foreground">
				<CheckIcon class="size-4" /> In library
			</span>
		{:else if status === 'downloadable'}
			<Button
				variant="outline"
				size="sm"
				onclick={onDownload}
				aria-label={`${downloadLabel} ${title}`}
			>
				<DownloadIcon />
				{downloadLabel}
			</Button>
		{:else if status === 'browserOnly'}
			<Button variant="ghost" size="sm" href={song.links[0].url} target="_blank">
				Open in browser
			</Button>
		{:else}
			<span class="text-xs text-muted-foreground">No link</span>
		{/if}
	</Table.Cell>
</Table.Row>
