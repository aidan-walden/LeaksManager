<script lang="ts">
	import EntityGrid from '$lib/components/shared/entity-grid.svelte';
	import CreateArtistCard from '$lib/components/features/create-artist-card.svelte';
	import { albumsHref } from '$lib/features/library/library-view';
	import type { Artist } from '$lib/ipc';

	let {
		artists,
		defaultThumbnail
	}: {
		artists: Artist[];
		defaultThumbnail: string;
	} = $props();

	// Artist edit and delete are not implemented yet; the menu items do nothing.
	function onDelete() {}
	function onClickEdit() {}
</script>

<EntityGrid
	data={artists}
	entityType="artist"
	{defaultThumbnail}
	createCardComponent={CreateArtistCard}
	resolveImage={(artist) => artist.image || defaultThumbnail}
	resolveHref={({ id }) => albumsHref({ type: 'artist', id })}
	onEdit={onClickEdit}
	{onDelete}
/>
