<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import ArrowUpIcon from '@lucide/svelte/icons/circle-arrow-up';
	import EllipsisIcon from '@lucide/svelte/icons/ellipsis';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import TableIcon from '@lucide/svelte/icons/table-2';
	import AddSourceDialog from '$lib/components/catalog/add-source-dialog.svelte';
	import AlbumHeader from '$lib/components/catalog/album-header.svelte';
	import AlbumList from '$lib/components/catalog/album-list.svelte';
	import ConfirmDialog from '$lib/components/catalog/confirm-dialog.svelte';
	import DownloadsCard from '$lib/components/catalog/downloads-card.svelte';
	import MainArtistDialog from '$lib/components/catalog/main-artist-dialog.svelte';
	import SongList from '$lib/components/catalog/song-list.svelte';
	import UpgradesView from '$lib/components/catalog/upgrades-view.svelte';
	import Badge from '$lib/components/ui/badge/badge.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu/index.js';
	import * as Select from '$lib/components/ui/select/index.js';
	import { Skeleton } from '$lib/components/ui/skeleton/index.js';
	import type { CatalogController } from '$lib/features/catalog/catalog-controller.svelte';
	import { formatAge } from '$lib/features/catalog/format';
	import { ownScroll } from '$lib/features/catalog/own-scroll';
	import type { UpgradesController } from '$lib/features/upgrades/upgrades-controller.svelte';
	import type { AlbumSummary } from '$lib/ipc';
	import { cn } from '$lib/utils';

	let {
		catalog,
		upgrades,
		albums,
		defaultThumbnail
	}: {
		catalog: CatalogController;
		upgrades: UpgradesController;
		albums: AlbumSummary[];
		defaultThumbnail: string;
	} = $props();

	let dialog = $state<'add' | 'mainArtist' | null>(null);
	let confirmingRemoval = $state(false);

	const source = $derived(catalog.source);
	const tab = $derived(catalog.tab);

	onMount(() => void catalog.open());

	// The songs to compare depend on the library, which `albums` stands for, and on the sheets.
	$effect(() => {
		void [albums, catalog.sources];
		untrack(() => upgrades.picker.refreshSoon());
	});
</script>

{#snippet skeleton()}
	<div class="flex gap-4" aria-busy="true" aria-label="Loading">
		<div class="flex w-60 shrink-0 flex-col gap-2">
			{#each { length: 8 }, i (i)}
				<Skeleton class="h-14 w-full" />
			{/each}
		</div>
		<Skeleton class="h-[30rem] flex-1" />
	</div>
{/snippet}

{#snippet message(title: string, text: string, action: string, onclick: () => void)}
	<div class="flex flex-1 flex-col items-center justify-center gap-3 py-16 text-center">
		<TableIcon class="size-10 text-muted-foreground" />
		<h1 class="text-lg font-semibold">{title}</h1>
		<p class="max-w-md text-sm text-muted-foreground">{text}</p>
		<Button {onclick} disabled={catalog.refreshing}>{action}</Button>
	</div>
{/snippet}

{#snippet openUpgrades()}
	<Button variant="outline" onclick={() => (upgrades.isOpen = true)}>
		<ArrowUpIcon />
		Upgrades
		{#if upgrades.list && upgrades.list.upgrades.length > 0}
			<Badge variant="secondary">{upgrades.list.upgrades.length.toLocaleString('en')}</Badge>
		{/if}
	</Button>
{/snippet}

{#if catalog.downloads.length > 0}
	<DownloadsCard {catalog} />
{/if}

{#if catalog.sources === null}
	{@render skeleton()}
{:else if upgrades.isOpen}
	<UpgradesView {upgrades} hasSheets={catalog.sources.length > 0} {defaultThumbnail} />
{:else if !source || !tab}
	{#if upgrades.hasLeftovers}
		<div class="flex justify-end">{@render openUpgrades()}</div>
	{/if}
	{@render message(
		'Browse new music from a tracker',
		'Add a Google Sheets tracker or the Juice WRLD API to see its albums and songs here, and download them straight into your library.',
		'Add a source',
		() => (dialog = 'add')
	)}
{:else}
	<div class="flex flex-wrap items-center gap-2">
		<Select.Root
			type="single"
			value={String(source.id)}
			onValueChange={(id) => catalog.selectSource(Number(id))}
		>
			<Select.Trigger class="max-w-80" aria-label="Source">
				<span class="truncate">{source.title}</span>
			</Select.Trigger>
			<Select.Content>
				{#each catalog.sources as { id, title } (id)}
					<Select.Item value={String(id)}>{title}</Select.Item>
				{/each}
			</Select.Content>
		</Select.Root>
		<Select.Root type="single" value={tab.gid} onValueChange={(gid) => catalog.selectTab(gid)}>
			<Select.Trigger class="max-w-60" aria-label="Tab of the source">
				<span class="truncate">{tab.name}</span>
			</Select.Trigger>
			<Select.Content>
				{#each source.tabs as { gid, name, hasSongs } (gid)}
					<Select.Item value={gid} label={name}>
						{name}
						{#if hasSongs === false}
							<span class="text-xs text-muted-foreground">no songs</span>
						{/if}
					</Select.Item>
				{/each}
			</Select.Content>
		</Select.Root>
		<Button variant="outline" onclick={() => catalog.refresh()} disabled={catalog.refreshing}>
			<RefreshCwIcon class={cn(catalog.refreshing && 'animate-spin')} />
			{catalog.refreshing ? 'Refreshing...' : 'Refresh'}
		</Button>
		{#if tab.fetchedAt !== null}
			<span class="text-xs text-muted-foreground">Updated {formatAge(tab.fetchedAt)}</span>
		{/if}
		<div class="ml-auto flex items-center gap-2">
			{@render openUpgrades()}
			<Button variant="outline" onclick={() => (dialog = 'add')}>Add a source</Button>
			<DropdownMenu.Root>
				<DropdownMenu.Trigger>
					{#snippet child({ props })}
						<Button {...props} variant="ghost" size="icon">
							<span class="sr-only">Source menu</span>
							<EllipsisIcon />
						</Button>
					{/snippet}
				</DropdownMenu.Trigger>
				<DropdownMenu.Content align="end">
					<DropdownMenu.Item onclick={() => (dialog = 'mainArtist')}>
						Set main artist
					</DropdownMenu.Item>
					<DropdownMenu.Item>
						{#snippet child({ props })}
							<a {...props} href={source.url} target="_blank">Open in browser</a>
						{/snippet}
					</DropdownMenu.Item>
					<DropdownMenu.Separator />
					<DropdownMenu.Item variant="destructive" onclick={() => (confirmingRemoval = true)}>
						Remove source
					</DropdownMenu.Item>
				</DropdownMenu.Content>
			</DropdownMenu.Root>
		</div>
	</div>

	{#if catalog.problem && tab.fetchedAt !== null}
		<p class="rounded border border-destructive/50 p-3 text-sm" role="alert">
			{catalog.problem.message}
			<span class="text-muted-foreground">
				You are seeing the copy from {formatAge(tab.fetchedAt)}.
			</span>
		</p>
	{/if}

	{#if tab.fetchedAt === null && catalog.problem}
		{@render message('This tab could not be read', catalog.problem.message, 'Try again', () =>
			catalog.refresh()
		)}
	{:else if !catalog.view || !catalog.page || tab.fetchedAt === null}
		{@render skeleton()}
	{:else if tab.hasSongs === false}
		<p class="rounded border p-8 text-center text-sm text-muted-foreground">
			This tab doesn't list songs. Choose another tab above.
		</p>
	{:else}
		<div class="flex items-start gap-4">
			<div {@attach ownScroll} class="sticky top-4 w-60 shrink-0 overflow-y-auto">
				<AlbumList
					albums={catalog.view.albums}
					songCount={catalog.view.songCount}
					selectedKey={catalog.albumKey}
					{defaultThumbnail}
					onSelect={(key) => catalog.selectAlbum(key)}
				/>
			</div>
			<div class="flex min-w-0 flex-1 flex-col gap-4">
				{#if catalog.album}
					{@const album = catalog.album}
					{#key album.key}
						<AlbumHeader
							{album}
							localAlbums={albums}
							{defaultThumbnail}
							onChangeAlbum={() => catalog.changeAlbum(album)}
						/>
					{/key}
				{/if}
				<SongList {catalog} view={catalog.view} page={catalog.page} />
			</div>
		</div>
	{/if}

	<ConfirmDialog
		bind:open={confirmingRemoval}
		title={`Remove “${source.title}”?`}
		description="This removes the source from the catalog. Songs you downloaded from it stay in your library."
		confirmLabel="Remove"
		onConfirm={() => catalog.removeSource(source.id)}
	/>
	{#if dialog === 'mainArtist'}
		<MainArtistDialog
			{source}
			onSave={(mainArtist) => catalog.setMainArtist(source.id, mainArtist)}
			onClose={() => (dialog = null)}
		/>
	{/if}
{/if}

{#if dialog === 'add'}
	<AddSourceDialog {catalog} onClose={() => (dialog = null)} />
{/if}
