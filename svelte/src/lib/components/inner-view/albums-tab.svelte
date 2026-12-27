<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import CreateAlbumCard from '$lib/components/features/create-album-card.svelte';
	import AlbumGrid from '$lib/components/library/album-grid.svelte';
	import AlbumView from '$lib/components/library/album-view.svelte';
	import Breadcrumbs, { type Crumb } from '$lib/components/library/breadcrumbs.svelte';
	import LoadedSongList from '$lib/components/library/loaded-song-list.svelte';
	import EmptyText from '$lib/components/shared/empty-text.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { plural } from '$lib/features/catalog/format';
	import type { LibrarySongs } from '$lib/features/library/library-songs.svelte';
	import {
		albumsHref,
		albumsOf,
		readAlbumsView,
		songsWithoutAlbum,
		tracksOf
	} from '$lib/features/library/library-view';
	import type { InitialData } from '$lib/ipc';

	let {
		data,
		librarySongs,
		defaultThumbnail,
		goBackTo,
		onUpload
	}: {
		data: Pick<InitialData, 'albums' | 'artists' | 'producers' | 'songs' | 'songsCount'>;
		librarySongs: LibrarySongs;
		defaultThumbnail: string;
		// Goes back in the history if the page is there, and says whether it did.
		goBackTo: (href: string) => boolean;
		onUpload: (files: File[], albumId: number) => Promise<void>;
	} = $props();

	let creatingAlbum = $state(false);

	const view = $derived(readAlbumsView(page.url.searchParams));
	const songs = $derived(librarySongs.all);
	const album = $derived(data.albums.find((album) => album.id === view.albumId));

	// The artist or producer, who can disappear while the view is open.
	const person = $derived.by(() => {
		if (!view.filter) return undefined;
		const { type, id } = view.filter;
		return (type === 'artist' ? data.artists : data.producers).find((person) => person.id === id);
	});
	const filter = $derived(person ? view.filter : null);
	const everyone = $derived<Crumb>(
		view.filter?.type === 'producer'
			? { label: 'Producers', href: '/producers/' }
			: { label: 'Artists', href: '/artists/' }
	);
	const albumParents = $derived<Crumb[]>(
		person
			? [everyone, { label: person.name, href: albumsHref(filter) }]
			: [{ label: 'Albums', href: albumsHref(null) }]
	);

	const albums = $derived(filter && songs ? albumsOf(data.albums, songs, filter) : []);
	const looseSongs = $derived(filter && songs ? songsWithoutAlbum(songs, filter) : []);

	const load = () => void librarySongs.load(data.songs, data.songsCount);
	$effect(() => {
		if (view.albumId || view.filter) load();
	});

	function openParent() {
		const { href } = albumParents[albumParents.length - 1];
		if (!goBackTo(href)) void goto(href);
	}
</script>

{#snippet gone(what: string, { label, href }: Crumb)}
	<EmptyText>
		<p>This {what} is no longer in your library.</p>
		<Button variant="outline" size="sm" {href}>Back to {label}</Button>
	</EmptyText>
{/snippet}

{#if view.albumId}
	{#if album}
		{#key album.id}
			<AlbumView
				{album}
				tracks={songs && tracksOf(songs, album.id)}
				failed={librarySongs.failed}
				parents={albumParents}
				{defaultThumbnail}
				{goBackTo}
				onRetry={load}
				onUpload={(files) => onUpload(files, album.id)}
				onDeleted={openParent}
			/>
		{/key}
	{:else}
		{@render gone('album', albumParents[albumParents.length - 1])}
	{/if}
{:else if view.filter}
	{#if person}
		<Breadcrumbs parents={[everyone]} current={person.name} {goBackTo} />
		<div class="flex flex-wrap items-center gap-x-4 gap-y-2">
			<div class="min-w-0 flex-1">
				<h1 class="text-lg font-semibold break-words">
					{view.filter.type === 'artist' ? 'Albums with' : 'Albums produced by'}
					{person.name}
				</h1>
				{#if songs}
					<p class="text-sm text-muted-foreground">
						{plural(albums.length, 'album')}{#if looseSongs.length > 0}, {plural(
								looseSongs.length,
								'song'
							)} without an album{/if}
					</p>
				{/if}
			</div>
			<Button variant="outline" size="sm" href={albumsHref(null)}>Show all albums</Button>
		</div>
		{#if !songs}
			<LoadedSongList songs={null} failed={librarySongs.failed} onRetry={load} emptyText="" />
		{:else if albums.length === 0 && looseSongs.length === 0}
			<EmptyText>There are no songs or albums with {person.name} yet.</EmptyText>
		{:else}
			<AlbumGrid {albums} {filter} {defaultThumbnail} {onUpload} />
			{#if looseSongs.length > 0}
				<h2 class="font-semibold">Songs without an album</h2>
				{#key person.id}
					<LoadedSongList songs={looseSongs} failed={false} onRetry={load} emptyText="" />
				{/key}
			{/if}
		{/if}
	{:else}
		{@render gone(view.filter.type, everyone)}
	{/if}
{:else}
	<div class="items-left flex flex-row gap-4">
		<Button onclick={() => (creatingAlbum = true)} aria-label="Create album">+</Button>
	</div>
	{#if creatingAlbum}
		<CreateAlbumCard bind:open={creatingAlbum} album={null} />
	{/if}
	<div class="mt-4">
		{#if data.albums.length === 0}
			<EmptyText>No albums yet.</EmptyText>
		{:else}
			<AlbumGrid albums={data.albums} {defaultThumbnail} {onUpload} />
		{/if}
	</div>
{/if}
