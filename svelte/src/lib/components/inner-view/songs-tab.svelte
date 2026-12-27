<script lang="ts">
	import { untrack } from 'svelte';
	import SongList from '$lib/components/library/song-list.svelte';
	import FileDropZone from '$lib/components/ui/file-drop-zone/file-drop-zone.svelte';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { clampPage } from '$lib/features/library/library-view';
	import type { SongReadable } from '$lib/ipc';

	let {
		songs: firstPageSongs,
		songsPerPage,
		songsCount,
		onUpload
	}: {
		songs: SongReadable[];
		songsPerPage: number;
		songsCount: number;
		onUpload: (files: File[]) => Promise<void>;
	} = $props();

	let currentPage = $state(0);
	// Rows for pages after the first. The first page comes from props.
	let laterPageSongs = $state<SongReadable[]>([]);
	let latestRequestId = 0;
	const { ipcActions } = getAppServicesContext();
	const visibleSongs = $derived(currentPage === 0 ? firstPageSongs : laterPageSongs);

	async function showPage(page: number) {
		const requestId = ++latestRequestId;
		const nextPage = clampPage(page, songsCount, songsPerPage);
		const rows =
			nextPage === 0
				? []
				: await ipcActions.getSongsReadable(songsPerPage, nextPage * songsPerPage);

		if (requestId !== latestRequestId) {
			return;
		}

		laterPageSongs = rows;
		currentPage = nextPage;
	}

	// Every song change ends in invalidateAll, which delivers new props. Reload the
	// current page then; showPage also moves back if that page no longer exists.
	$effect(() => {
		void firstPageSongs;
		void songsCount;
		untrack(() => void showPage(currentPage));
	});
</script>

<!-- Files can be dropped anywhere in the view, also below a short list. -->
<FileDropZone
	{onUpload}
	class="flex h-auto flex-1 flex-col items-stretch justify-start rounded-none border-0 p-0 opacity-100"
	clickable={false}
>
	<SongList
		songs={visibleSongs}
		total={songsCount}
		pageIndex={currentPage}
		{songsPerPage}
		onShowPage={showPage}
		emptyText="No songs yet. Drop audio files here to add them."
	/>
</FileDropZone>
