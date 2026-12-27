<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import CreateAlbumCard from '$lib/components/features/create-album-card.svelte';
	import EntityActionsMenu from '$lib/components/shared/entity-actions-menu.svelte';
	import EntityCard from '$lib/components/shared/entity-card.svelte';
	import FileDropZone from '$lib/components/ui/file-drop-zone/file-drop-zone.svelte';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { albumHref, type LibraryFilter } from '$lib/features/library/library-view';
	import type { AlbumSummary } from '$lib/ipc';
	import { toAssetUrl } from '$lib/utils';
	import { notifyTagWriteFailures } from '$lib/utils/tag-write-failures';

	let {
		albums,
		filter = null,
		defaultThumbnail,
		onUpload
	}: {
		albums: AlbumSummary[];
		// Where the albums are shown, so that an opened album leads back there.
		filter?: LibraryFilter | null;
		defaultThumbnail: string;
		onUpload: (files: File[], albumId: number) => Promise<void>;
	} = $props();

	const { ipcActions } = getAppServicesContext();
	let editing = $state(false);
	let editedAlbum = $state<AlbumSummary | null>(null);

	function onEdit(album: AlbumSummary) {
		editedAlbum = album;
		editing = true;
	}

	async function onDelete(id: number) {
		notifyTagWriteFailures(await ipcActions.deleteAlbum(id));
		await invalidateAll();
	}
</script>

{#if editing}
	<CreateAlbumCard bind:open={editing} album={editedAlbum} />
{/if}

<div class="flex flex-row flex-wrap gap-4">
	{#each albums as album (album.id)}
		<FileDropZone
			onUpload={(files) => onUpload(files, album.id)}
			class="contents"
			clickable={false}
			accept="audio/*"
		>
			<EntityCard
				name={album.name}
				href={albumHref(album.id, filter)}
				image={toAssetUrl(album.artworkPath) || defaultThumbnail}
			>
				{#if album.artists.length > 0}
					<p class="block text-xs break-words text-muted-foreground">
						{album.artists.map((artist) => artist.name).join(', ')}
					</p>
				{/if}
				{#snippet menu()}
					<EntityActionsMenu
						name={album.name}
						onEdit={() => onEdit(album)}
						onDelete={() => onDelete(album.id)}
					/>
				{/snippet}
			</EntityCard>
		</FileDropZone>
	{/each}
</div>
