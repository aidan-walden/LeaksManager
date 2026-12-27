<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import SongRow from './song-row.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import * as Table from '$lib/components/ui/table/index.js';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { plural } from '$lib/features/catalog/format';
	import type { SongReadable } from '$lib/ipc';

	let {
		songs,
		total,
		pageIndex,
		songsPerPage,
		onShowPage,
		inAlbum = false,
		emptyText
	}: {
		// The songs of this page.
		songs: SongReadable[];
		total: number;
		pageIndex: number;
		songsPerPage: number;
		onShowPage: (pageIndex: number) => Promise<void> | void;
		inAlbum?: boolean;
		emptyText: string;
	} = $props();

	const { ipcActions } = getAppServicesContext();
	const pageCount = $derived(Math.max(Math.ceil(total / songsPerPage), 1));
	let list = $state<HTMLElement | null>(null);

	async function onDelete(id: number) {
		await ipcActions.deleteSong(id);
		await invalidateAll();
	}

	async function showPage(page: number) {
		await onShowPage(page);
		list?.scrollIntoView({ block: 'start' });
	}
</script>

<section bind:this={list} class="flex min-w-0 flex-col gap-3" aria-label="Songs">
	{#if total === 0}
		<p class="rounded border p-8 text-center text-sm text-muted-foreground">{emptyText}</p>
	{:else}
		<p class="text-sm text-muted-foreground">{plural(total, 'song')}</p>
		<div class="rounded border">
			<Table.Root>
				<Table.Header>
					<Table.Row>
						{#if inAlbum}
							<Table.Head class="w-10 text-right">
								<span aria-hidden="true">#</span>
								<span class="sr-only">Track</span>
							</Table.Head>
						{/if}
						<Table.Head>Song</Table.Head>
						<Table.Head class="w-14">Length</Table.Head>
						<Table.Head class="w-20">Format</Table.Head>
						<Table.Head class="w-12"><span class="sr-only">Actions</span></Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					<!-- By ID, or an open form would move on to another song when the list changes. -->
					{#each songs as song (song.id)}
						<SongRow {song} {inAlbum} {onDelete} />
					{/each}
				</Table.Body>
			</Table.Root>
		</div>
	{/if}

	{#if pageCount > 1}
		<div class="flex items-center justify-end gap-2 text-sm">
			<span class="text-muted-foreground">Page {pageIndex + 1} of {pageCount}</span>
			<Button
				variant="outline"
				size="sm"
				disabled={pageIndex === 0}
				onclick={() => showPage(pageIndex - 1)}
			>
				Previous
			</Button>
			<Button
				variant="outline"
				size="sm"
				disabled={pageIndex >= pageCount - 1}
				onclick={() => showPage(pageIndex + 1)}
			>
				Next
			</Button>
		</div>
	{/if}
</section>
