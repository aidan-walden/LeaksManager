<script lang="ts">
	import type { CatalogAlbum } from '$lib/ipc';
	import { plural } from '$lib/features/catalog/format';
	import { cn, toAssetUrl } from '$lib/utils';

	let {
		albums,
		songCount,
		selectedKey,
		defaultThumbnail,
		onSelect
	}: {
		albums: CatalogAlbum[];
		songCount: number;
		selectedKey: string | null;
		defaultThumbnail: string;
		onSelect: (key: string | null) => void;
	} = $props();
</script>

{#snippet row(key: string | null, name: string, details: string, artwork?: string | null)}
	<button
		type="button"
		class={cn(
			'flex w-full items-center gap-3 rounded-md p-2 text-left hover:bg-accent',
			selectedKey === key && 'bg-accent'
		)}
		aria-current={selectedKey === key}
		title={name}
		onclick={() => onSelect(key)}
	>
		{#if artwork !== undefined}
			<img
				src={toAssetUrl(artwork) || defaultThumbnail}
				alt=""
				loading="lazy"
				class="size-10 shrink-0 rounded object-cover"
			/>
		{/if}
		<span class="min-w-0 flex-1">
			<span class="block truncate text-sm font-medium">{name}</span>
			<span class="block truncate text-xs text-muted-foreground">{details}</span>
		</span>
	</button>
{/snippet}

<nav aria-label="Albums in this tab" class="flex flex-col gap-1">
	{@render row(null, 'All songs', plural(songCount, 'song'))}
	{#each albums as album (album.key)}
		{@render row(
			album.key,
			album.name,
			[
				album.year,
				plural(album.songCount, 'song'),
				album.inLibraryCount > 0 && `${album.inLibraryCount.toLocaleString('en')} in library`
			]
				.filter(Boolean)
				.join(' · '),
			album.artworkPath
		)}
	{/each}
</nav>
