<script lang="ts">
	import SongList from './song-list.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Skeleton } from '$lib/components/ui/skeleton/index.js';
	import { clampPage } from '$lib/features/library/library-view';
	import type { SongReadable } from '$lib/ipc';

	// Shows songs that are all in memory, in pages, or what is up with loading them.
	let {
		songs,
		failed,
		onRetry,
		inAlbum = false,
		emptyText
	}: {
		songs: SongReadable[] | null; // null while they load
		failed: boolean;
		onRetry: () => void;
		inAlbum?: boolean;
		emptyText: string;
	} = $props();

	const songsPerPage = 50;
	let chosenPage = $state(0);
	const pageIndex = $derived(clampPage(chosenPage, songs?.length ?? 0, songsPerPage));
</script>

{#if songs}
	<SongList
		songs={songs.slice(pageIndex * songsPerPage, (pageIndex + 1) * songsPerPage)}
		total={songs.length}
		{pageIndex}
		{songsPerPage}
		onShowPage={(page) => {
			chosenPage = page;
		}}
		{inAlbum}
		{emptyText}
	/>
{:else if failed}
	<div class="flex flex-col items-center gap-3 rounded border p-8 text-sm text-muted-foreground">
		<p>The songs could not be loaded.</p>
		<Button variant="outline" size="sm" onclick={onRetry}>Try again</Button>
	</div>
{:else}
	<div aria-busy="true" aria-label="Loading"><Skeleton class="h-60 w-full" /></div>
{/if}
