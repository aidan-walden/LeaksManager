<script lang="ts">
	import SongsTab from './inner-view/songs-tab.svelte';
	import AlbumsTab from './inner-view/albums-tab.svelte';
	import ArtistsTab from './inner-view/artists-tab.svelte';
	import ProducersTab from './inner-view/producers-tab.svelte';
	import CatalogTab from './inner-view/catalog-tab.svelte';
	import { onMount } from 'svelte';
	import { Events } from '@wailsio/runtime';
	import { afterNavigate, invalidateAll } from '$app/navigation';
	import { CatalogController } from '$lib/features/catalog/catalog-controller.svelte';
	import { LibrarySongs } from '$lib/features/library/library-songs.svelte';
	import { Trail } from '$lib/features/library/trail';
	import { SongImportController } from '$lib/features/song-import/song-import-controller.svelte';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import ArtistMappingDialog from '$lib/components/artist-mapping-dialog.svelte';
	import AlbumMappingDialog from '$lib/components/catalog/album-mapping-dialog.svelte';
	import ArtworkChoiceDialog from '$lib/components/artwork-choice-dialog.svelte';
	import { isEditing } from '$lib/features/icloud-sync/icloud-sync-state.svelte';
	import { UpgradesController } from '$lib/features/upgrades/upgrades-controller.svelte';
	import type { CatalogDownload, InitialData, UpgradeCheck } from '$lib/ipc';

	let { tab, data }: { tab: string; data: InitialData } = $props();

	const { ipcActions } = getAppServicesContext();

	const defaultThumbnail = '/images/default-album.png';
	const songImport = new SongImportController({
		onComplete: () => invalidateAll(),
		ipcActions
	});
	const catalog = new CatalogController({ onLibraryChange: () => invalidateAll(), ipcActions });

	const librarySongs = new LibrarySongs(ipcActions);
	const trail = new Trail();
	afterNavigate((navigation) => trail.follow(navigation));

	function goBackTo(href: string): boolean {
		const steps = trail.stepsBackTo(href);
		if (steps > 0) history.go(-steps);
		return steps > 0;
	}

	const upgrades = new UpgradesController({
		onLibraryChange: () => invalidateAll(),
		isDialogOpen: isEditing,
		ipcActions
	});

	onMount(() => {
		void upgrades.load();
		return Events.On('catalog-upgrades', ({ data }: { data: UpgradeCheck }) =>
			upgrades.updateCheck(data)
		);
	});

	onMount(() => {
		void catalog.loadDownloads();
		return Events.On('catalog-downloads', ({ data }: { data: CatalogDownload[] }) =>
			catalog.updateDownloads(data)
		);
	});
</script>

{#if tab === 'songs'}
	<SongsTab
		songs={data.songs}
		songsPerPage={data.songsPerPage}
		songsCount={data.songsCount}
		onUpload={async (files) => {
			await songImport.handleUpload(files);
		}}
	/>
{:else if tab === 'albums'}
	<AlbumsTab
		{data}
		{librarySongs}
		{defaultThumbnail}
		{goBackTo}
		onUpload={async (files, albumId) => {
			await songImport.handleUpload(files, albumId);
		}}
	/>
{:else if tab === 'artists'}
	<ArtistsTab artists={data.artists} {defaultThumbnail} />
{:else if tab === 'producers'}
	<ProducersTab producers={data.producers} artists={data.artists} />
{:else if tab === 'catalog'}
	<CatalogTab {catalog} {upgrades} albums={data.albums} {defaultThumbnail} />
{/if}

<!-- Artist Mapping Dialog -->
<ArtistMappingDialog
	bind:open={songImport.showArtistMappingDialog}
	unmappedArtists={songImport.unmappedArtists}
	existingArtists={data.artists}
	onResolve={songImport.handleArtistMapping}
	onCancel={songImport.handleArtistMappingCancel}
/>

<!-- Artwork Choice Dialog -->
<ArtworkChoiceDialog
	bind:open={songImport.showArtworkChoiceDialog}
	filesWithArtwork={songImport.filesWithArtworkCount}
	onChoice={songImport.handleArtworkChoice}
/>

<!-- Questions about catalog downloads, which go on in every view -->
{#if catalog.albumQuestion}
	{#key catalog.albumQuestion}
		<AlbumMappingDialog
			album={catalog.albumQuestion.album}
			remaining={catalog.albumQuestion.remaining}
			localAlbums={data.albums}
			{defaultThumbnail}
			onChoose={(localAlbumId) => catalog.chooseAlbum(localAlbumId)}
			onCancel={() => catalog.albumQuestion?.settle(false)}
		/>
	{/key}
{:else if catalog.artistQuestion && !songImport.showArtistMappingDialog}
	{#key catalog.artistQuestion}
		<ArtistMappingDialog
			open={true}
			unmappedArtists={catalog.artistQuestion}
			existingArtists={data.artists}
			cancelLabel="Later"
			onResolve={(mapping) => catalog.resolveArtists(mapping)}
			onCancel={() => catalog.postponeArtists()}
		/>
	{/key}
{/if}
