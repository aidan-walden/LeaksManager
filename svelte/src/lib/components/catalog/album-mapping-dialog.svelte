<script lang="ts">
	import * as Dialog from '$lib/components/ui/dialog/index.js';
	import Badge from '$lib/components/ui/badge/badge.svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import type { AlbumSummary, CatalogAlbum } from '$lib/ipc';
	import { toAssetUrl } from '$lib/utils';

	// Mount this once per question: nothing may be chosen when it opens.
	let {
		album,
		remaining,
		localAlbums,
		defaultThumbnail,
		onChoose,
		onCancel
	}: {
		album: CatalogAlbum;
		remaining: number;
		localAlbums: AlbumSummary[];
		defaultThumbnail: string;
		onChoose: (localAlbumId: number | null) => Promise<void>;
		onCancel: () => void;
	} = $props();

	let choice = $state<number | 'new' | null>(null);
	let search = $state('');
	let saving = $state(false);

	const current = $derived(localAlbums.find((local) => local.id === album.localAlbumId));
	const suggested = $derived(localAlbums.find((local) => local.id === album.suggestedAlbumId));
	const matches = $derived.by(() => {
		const words = search.toLowerCase().split(/\s+/).filter(Boolean);
		const found = localAlbums.filter((local) => {
			const text = [local.name, ...local.artists.map((artist) => artist.name)]
				.join(' ')
				.toLowerCase();
			return words.every((word) => text.includes(word));
		});
		if (words.length > 0) return found;
		const first = current ?? suggested;
		return first ? [first, ...found.filter((local) => local !== first)] : found;
	});
	const chosen = $derived(localAlbums.find((local) => local.id === choice));

	async function confirm() {
		if (choice === null) return;
		saving = true;
		try {
			await onChoose(choice === 'new' ? null : choice);
		} catch {
			// The failed action already showed a toast. Let the user choose again.
		} finally {
			saving = false;
		}
	}
</script>

{#snippet option(
	value: number | 'new',
	artwork: string | null,
	name: string,
	details: string,
	badge: string | null
)}
	<label
		class="relative flex cursor-pointer items-center gap-3 rounded-md border border-transparent p-2 hover:bg-accent has-checked:border-primary has-checked:bg-accent has-focus-visible:ring-2 has-focus-visible:ring-ring has-disabled:cursor-not-allowed has-disabled:opacity-60"
	>
		<input
			type="radio"
			name="local-album"
			class="sr-only"
			{value}
			bind:group={choice}
			disabled={saving || (value === 'new' && album.artists.length === 0)}
		/>
		<img
			src={toAssetUrl(artwork) || defaultThumbnail}
			alt=""
			loading="lazy"
			class="size-12 shrink-0 rounded object-cover"
		/>
		<span class="min-w-0 flex-1">
			<span class="block truncate text-sm font-medium">{name}</span>
			<span class="block truncate text-xs text-muted-foreground">{details}</span>
		</span>
		{#if badge}
			<Badge variant="secondary">{badge}</Badge>
		{/if}
	</label>
{/snippet}

<Dialog.Root
	bind:open={
		() => true,
		(open) => {
			if (!open && !saving) onCancel();
		}
	}
>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>Where should songs from “{album.name}” go?</Dialog.Title>
			<Dialog.Description>
				{#if current || album.createsAlbum}
					This only affects songs you download from now on.
				{:else}
					They take on the album's name, artwork and other details. You are asked once per album,
					and can change it later.
				{/if}
				{#if remaining > 1}
					{remaining} albums left to choose.
				{/if}
			</Dialog.Description>
		</Dialog.Header>

		<fieldset class="flex min-w-0 flex-col gap-3">
			<legend class="sr-only">Album in your library</legend>
			<div class="rounded-md border">
				{@render option(
					'new',
					album.artworkPath,
					album.name,
					[album.artists.join(', '), album.year].filter(Boolean).join(' · '),
					album.createsAlbum ? 'Create New (current)' : 'Create New'
				)}
			</div>
			{#if album.artists.length === 0}
				<p class="text-xs text-muted-foreground">
					To create this album, first set the sheet's main artist in the sheet's menu.
				</p>
			{/if}

			{#if localAlbums.length > 0}
				<Input
					bind:value={search}
					type="search"
					placeholder="Or search your albums..."
					aria-label="Search your albums"
					disabled={saving}
				/>
				<div class="h-64 overflow-y-auto">
					{#each matches as local (local.id)}
						{@render option(
							local.id,
							local.artworkPath,
							local.name,
							[local.artists.map((artist) => artist.name).join(', '), local.year]
								.filter(Boolean)
								.join(' · '),
							local === current ? 'Current' : local === suggested ? 'Best match' : null
						)}
					{:else}
						<p class="p-4 text-center text-sm text-muted-foreground">No album found.</p>
					{/each}
				</div>
			{/if}
		</fieldset>

		<Dialog.Footer>
			<Button variant="outline" onclick={onCancel} disabled={saving}>Cancel</Button>
			<Button onclick={confirm} disabled={choice === null || saving} class="max-w-72">
				<span class="truncate">
					{choice === 'new'
						? 'Use a new album'
						: chosen
							? `Use “${chosen.name}”`
							: 'Choose an album'}
				</span>
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
