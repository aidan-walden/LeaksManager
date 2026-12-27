<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import Breadcrumbs, { type Crumb } from './breadcrumbs.svelte';
	import LoadedSongList from './loaded-song-list.svelte';
	import CreateAlbumCard from '$lib/components/features/create-album-card.svelte';
	import EntityActionsMenu from '$lib/components/shared/entity-actions-menu.svelte';
	import FileDropZone from '$lib/components/ui/file-drop-zone/file-drop-zone.svelte';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import type { AlbumSummary, SongReadable } from '$lib/ipc';
	import { toAssetUrl } from '$lib/utils';
	import { notifyTagWriteFailures } from '$lib/utils/tag-write-failures';

	let {
		album,
		tracks,
		failed,
		parents,
		defaultThumbnail,
		goBackTo,
		onRetry,
		onUpload,
		onDeleted
	}: {
		album: AlbumSummary;
		tracks: SongReadable[] | null; // null while they load
		failed: boolean;
		parents: Crumb[];
		defaultThumbnail: string;
		goBackTo: (href: string) => boolean;
		onRetry: () => void;
		onUpload: (files: File[]) => Promise<void>;
		onDeleted: () => void;
	} = $props();

	const { ipcActions } = getAppServicesContext();
	let editing = $state(false);

	async function onDelete() {
		notifyTagWriteFailures(await ipcActions.deleteAlbum(album.id));
		onDeleted();
		await invalidateAll();
	}
</script>

<Breadcrumbs {parents} current={album.name} {goBackTo} />

{#if editing}
	<CreateAlbumCard bind:open={editing} {album} />
{/if}

<FileDropZone
	{onUpload}
	clickable={false}
	accept="audio/*"
	class="flex h-auto flex-1 flex-col items-stretch justify-start gap-4 rounded-none border-0 p-0 opacity-100"
>
	<header class="flex gap-4 rounded border p-4">
		<img
			src={toAssetUrl(album.artworkPath) || defaultThumbnail}
			alt={`Artwork of ${album.name}`}
			class="size-24 shrink-0 rounded-md object-cover sm:size-36"
		/>
		<div class="flex min-w-0 flex-1 flex-col gap-1">
			<h1 class="text-lg font-semibold break-words">{album.name}</h1>
			<p class="text-sm break-words text-muted-foreground">
				{[album.artists.map((artist) => artist.name).join(', '), album.year, album.genre]
					.filter(Boolean)
					.join(' · ')}
			</p>
		</div>
		<EntityActionsMenu name={album.name} onEdit={() => (editing = true)} {onDelete} />
	</header>

	<LoadedSongList
		songs={tracks}
		{failed}
		{onRetry}
		inAlbum
		emptyText="This album has no songs. Drop audio files here to add some."
	/>
</FileDropZone>
