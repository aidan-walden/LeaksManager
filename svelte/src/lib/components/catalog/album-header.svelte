<script lang="ts">
	import { Button } from '$lib/components/ui/button/index.js';
	import type { AlbumSummary, CatalogAlbum } from '$lib/ipc';
	import { toAssetUrl } from '$lib/utils';

	// Mount this once per album, so that a long description starts collapsed.
	let {
		album,
		localAlbums,
		defaultThumbnail,
		onChangeAlbum
	}: {
		album: CatalogAlbum;
		localAlbums: AlbumSummary[];
		defaultThumbnail: string;
		onChangeAlbum: () => void;
	} = $props();

	let expanded = $state(false);

	const localAlbum = $derived(localAlbums.find((local) => local.id === album.localAlbumId));
	const about = $derived([album.description, album.timeline].filter(Boolean).join('\n\n'));
	const isLong = $derived(about.length > 280 || about.split('\n').length > 3);
</script>

<header class="flex gap-4 rounded border p-4">
	<img
		src={toAssetUrl(album.artworkPath) || defaultThumbnail}
		alt={`Artwork of ${album.name}`}
		class="size-36 shrink-0 rounded-md object-cover"
	/>
	<div class="flex min-w-0 flex-1 flex-col gap-1">
		<h2 class="text-lg font-semibold">{album.name}</h2>
		<p class="text-sm text-muted-foreground">
			{[album.artists.join(', '), album.year, album.label].filter(Boolean).join(' · ')}
		</p>
		{#if album.altNames.length > 0}
			<p class="text-xs text-muted-foreground">Also known as {album.altNames.join(', ')}</p>
		{/if}
		{#if album.execProducers.length > 0}
			<p class="text-xs text-muted-foreground">
				Executive produced by {album.execProducers.join(', ')}
			</p>
		{/if}
		{#if about}
			<p class={['mt-1 text-sm whitespace-pre-line', isLong && !expanded && 'line-clamp-3']}>
				{about}
			</p>
			{#if isLong}
				<Button
					variant="link"
					size="sm"
					class="h-auto self-start p-0"
					onclick={() => (expanded = !expanded)}
				>
					{expanded ? 'Show less' : 'Show more'}
				</Button>
			{/if}
		{/if}
		<div class="mt-auto flex items-center gap-2 pt-2 text-sm">
			{#if localAlbum}
				<span class="truncate">
					Songs go to <span class="font-medium">{localAlbum.name}</span>
				</span>
				<Button variant="outline" size="sm" onclick={onChangeAlbum}>Change</Button>
			{:else if album.createsAlbum}
				<span>
					Songs go to a new album, <span class="font-medium">{album.name}</span>, created with the
					first download
				</span>
				<Button variant="outline" size="sm" onclick={onChangeAlbum}>Change</Button>
			{:else}
				<span class="text-muted-foreground">
					You choose the album in your library with the first download.
				</span>
				<Button variant="outline" size="sm" onclick={onChangeAlbum}>Choose now</Button>
			{/if}
		</div>
	</div>
</header>
