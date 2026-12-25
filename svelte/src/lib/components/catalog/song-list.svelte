<script lang="ts">
	import SongRow from './song-row.svelte';
	import ConfirmDialog from './confirm-dialog.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Checkbox } from '$lib/components/ui/checkbox/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import * as Select from '$lib/components/ui/select/index.js';
	import * as Table from '$lib/components/ui/table/index.js';
	import {
		isActive,
		SONGS_PER_PAGE,
		type CatalogController
	} from '$lib/features/catalog/catalog-controller.svelte';
	import { downloadAllLabel, plural, songState } from '$lib/features/catalog/format';
	import type { CatalogSongPage, CatalogTabView } from '$lib/ipc';

	let {
		catalog,
		view,
		page
	}: { catalog: CatalogController; view: CatalogTabView; page: CatalogSongPage } = $props();

	// Downloading more songs than this at once is confirmed first.
	const manySongs = 25;
	let confirmingAll = $state(false);

	const pageCount = $derived(Math.max(Math.ceil(page.total / SONGS_PER_PAGE), 1));
	const selectable = $derived(
		page.songs.filter((song) => {
			const download = catalog.downloadOf(song.key);
			return songState(song) === 'downloadable' && !(download && isActive(download));
		})
	);
	const selectedOnPage = $derived(selectable.filter((song) => catalog.selected.has(song.key)));

	function select(keys: string[], selected: boolean) {
		for (const key of keys) {
			if (selected) catalog.selected.add(key);
			else catalog.selected.delete(key);
		}
	}

	async function downloadSelected() {
		if ((await catalog.download([...catalog.selected])) > 0) catalog.selected.clear();
	}

	function downloadAll() {
		if (page.downloadableTotal > manySongs) confirmingAll = true;
		else void catalog.download(null);
	}

	async function showPage(pageIndex: number) {
		await catalog.showPage(pageIndex);
		list?.scrollIntoView({ block: 'start' });
	}

	let list = $state<HTMLElement | null>(null);
</script>

{#snippet filter(name: 'type' | 'quality' | 'availability', label: string, values: string[])}
	{#if values.length > 1}
		<Select.Root
			type="single"
			value={catalog.filters[name] || 'all'}
			onValueChange={(value) => catalog.setFilters({ [name]: value === 'all' ? '' : value })}
		>
			<Select.Trigger size="sm" class="max-w-44" aria-label={label}>
				<span class="truncate">{catalog.filters[name] || label}</span>
			</Select.Trigger>
			<Select.Content>
				<Select.Item value="all">{label}: all</Select.Item>
				{#each values as value (value)}
					<Select.Item {value}>{value}</Select.Item>
				{/each}
			</Select.Content>
		</Select.Root>
	{/if}
{/snippet}

<section bind:this={list} class="flex min-w-0 flex-col gap-3" aria-label="Songs">
	<div class="flex flex-wrap items-center gap-2">
		<Input
			type="search"
			class="h-8 w-56"
			placeholder="Search songs, people, notes..."
			aria-label="Search songs"
			value={catalog.filters.search}
			oninput={(event) => catalog.setSearch(event.currentTarget.value)}
		/>
		{@render filter('type', 'Type', view.types)}
		{@render filter('quality', 'Quality', view.qualities)}
		{@render filter('availability', 'Availability', view.availabilities)}
		<Label class="font-normal">
			<Checkbox
				checked={catalog.filters.downloadableOnly}
				onCheckedChange={(downloadableOnly) => catalog.setFilters({ downloadableOnly })}
			/>
			Downloadable only
		</Label>
		<Label class="font-normal">
			<Checkbox
				checked={catalog.filters.hideInLibrary}
				onCheckedChange={(hideInLibrary) => catalog.setFilters({ hideInLibrary })}
			/>
			Hide songs in library
		</Label>
		{#if catalog.hasFilters}
			<Button variant="ghost" size="sm" onclick={() => catalog.clearFilters()}>Clear filters</Button
			>
		{/if}
	</div>

	<div class="flex min-h-8 items-center gap-2 text-sm">
		<span class="flex-1 text-muted-foreground">
			{plural(page.total, 'song')}{#if catalog.selected.size > 0}, {catalog.selected.size.toLocaleString(
					'en'
				)} selected{/if}
		</span>
		{#if catalog.selected.size > 0}
			<Button variant="ghost" size="sm" onclick={() => catalog.selected.clear()}>
				Clear selection
			</Button>
			<Button size="sm" onclick={downloadSelected}>Download selected</Button>
		{:else if page.downloadableTotal > 0}
			<Button variant="outline" size="sm" onclick={downloadAll}>
				{downloadAllLabel(page.downloadableTotal)}
			</Button>
		{/if}
	</div>

	{#if page.songs.length === 0}
		<p class="rounded border p-8 text-center text-sm text-muted-foreground">
			{catalog.hasFilters ? 'No songs match these filters.' : 'This album has no songs.'}
		</p>
	{:else}
		<div class="rounded border">
			<Table.Root>
				<Table.Header>
					<Table.Row>
						<Table.Head class="w-8">
							<Checkbox
								checked={selectedOnPage.length > 0 && selectedOnPage.length === selectable.length}
								indeterminate={selectedOnPage.length > 0 &&
									selectedOnPage.length < selectable.length}
								onCheckedChange={(selected) =>
									select(
										selectable.map((song) => song.key),
										selected
									)}
								disabled={selectable.length === 0}
								aria-label="Select all songs on this page"
							/>
						</Table.Head>
						<Table.Head>Song</Table.Head>
						<Table.Head class="w-14">Length</Table.Head>
						<Table.Head class="w-44">Type and quality</Table.Head>
						<Table.Head class="w-36"></Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#each page.songs as song (song.key)}
						<SongRow
							{song}
							download={catalog.downloadOf(song.key)}
							showAlbum={catalog.albumKey === null}
							selected={catalog.selected.has(song.key)}
							onSelect={(selected) => select([song.key], selected)}
							onDownload={() => catalog.download([song.key])}
						/>
					{/each}
				</Table.Body>
			</Table.Root>
		</div>
	{/if}

	{#if pageCount > 1}
		<div class="flex items-center justify-end gap-2 text-sm">
			<span class="text-muted-foreground">Page {catalog.pageIndex + 1} of {pageCount}</span>
			<Button
				variant="outline"
				size="sm"
				disabled={catalog.pageIndex === 0}
				onclick={() => showPage(catalog.pageIndex - 1)}
			>
				Previous
			</Button>
			<Button
				variant="outline"
				size="sm"
				disabled={catalog.pageIndex >= pageCount - 1}
				onclick={() => showPage(catalog.pageIndex + 1)}
			>
				Next
			</Button>
		</div>
	{/if}
</section>

<ConfirmDialog
	bind:open={confirmingAll}
	title={`Download ${plural(page.downloadableTotal, 'song')}?`}
	description="The songs are added to your library in the background. This can take a while and use a lot of disk space. You can cancel at any time."
	confirmLabel="Download"
	onConfirm={() => catalog.download(null)}
/>
