<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import XIcon from '@lucide/svelte/icons/x';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Progress } from '$lib/components/ui/progress/index.js';
	import {
		isActive,
		type CatalogController
	} from '$lib/features/catalog/catalog-controller.svelte';
	import { formatMegabytes, progressOf } from '$lib/features/catalog/format';
	import { containScroll } from '$lib/features/catalog/own-scroll';
	import type { CatalogDownload } from '$lib/ipc';

	let { catalog }: { catalog: CatalogController } = $props();

	let expanded = $state(true);

	const active = $derived(catalog.downloads.filter(isActive));
	const failed = $derived(catalog.downloads.filter((download) => download.status === 'failed'));
	const done = $derived(catalog.downloads.filter((download) => download.status === 'done'));
	// What needs attention first, then what is running, then the rest.
	const order = { failed: 0, needsArtists: 0, downloading: 1, importing: 1 } as Record<
		string,
		number
	>;
	const sorted = $derived(
		catalog.downloads.toSorted((a, b) => (order[a.status] ?? 2) - (order[b.status] ?? 2))
	);
	const visibleRows = 50;

	const summary = $derived(
		[
			active.length > 0 && `${active.length.toLocaleString('en')} in progress`,
			done.length > 0 && `${done.length.toLocaleString('en')} done`,
			failed.length > 0 && `${failed.length.toLocaleString('en')} failed`
		]
			.filter(Boolean)
			.join(', ')
	);

	function describe(download: CatalogDownload): string {
		switch (download.status) {
			case 'queued':
				return 'Waiting';
			case 'downloading':
				return download.total > 0
					? `${formatMegabytes(download.received)} of ${formatMegabytes(download.total)}`
					: formatMegabytes(download.received);
			case 'importing':
				return 'Adding to the library';
			case 'needsArtists':
				return 'Waiting for you to map its artists';
			case 'done':
				return download.note ?? 'In library';
			case 'cancelled':
				return 'Cancelled';
			default:
				return download.error ?? 'Failed';
		}
	}
</script>

<section class="rounded border" aria-label="Downloads">
	<div class="flex items-center gap-2 p-2 pl-4">
		<button
			type="button"
			class="flex-1 text-left text-sm font-medium"
			aria-expanded={expanded}
			onclick={() => (expanded = !expanded)}
		>
			Downloads
			<span class="ml-2 font-normal text-muted-foreground">{summary}</span>
		</button>
		{#if catalog.isWaitingForArtists}
			<Button size="sm" onclick={() => catalog.askForArtists()}>Map artists</Button>
		{/if}
		{#if active.length > 0}
			<Button variant="ghost" size="sm" onclick={() => catalog.cancelDownloads([])}>
				Cancel all
			</Button>
		{/if}
		{#if active.length < catalog.downloads.length}
			<Button variant="ghost" size="sm" onclick={() => catalog.clearFinished()}>
				Clear finished
			</Button>
		{/if}
	</div>
	{#if expanded}
		<ul {@attach containScroll} class="max-h-56 divide-y overflow-y-auto border-t">
			{#each sorted.slice(0, visibleRows) as download (download.id)}
				<li class="flex items-center gap-3 px-4 py-2 text-sm">
					<div class="min-w-0 flex-1">
						<p class="truncate">{download.title}</p>
						<p
							class={[
								'text-xs',
								download.status === 'failed' ? 'text-destructive' : 'text-muted-foreground'
							]}
						>
							{describe(download)}
						</p>
					</div>
					{#if download.status === 'downloading'}
						<Progress
							value={progressOf(download) ?? 0}
							class="w-32"
							aria-label={`Progress of ${download.title}`}
						/>
					{/if}
					{#if download.status === 'failed' && download.browserUrl}
						<Button variant="outline" size="sm" href={download.browserUrl} target="_blank">
							Open in browser
						</Button>
					{/if}
					{#if download.status === 'done'}
						<CheckIcon class="size-4 text-muted-foreground" />
					{:else if isActive(download) && download.status !== 'importing'}
						<Button
							variant="ghost"
							size="icon"
							class="size-8"
							aria-label={`Cancel ${download.title}`}
							onclick={() => catalog.cancelDownloads([download.id])}
						>
							<XIcon />
						</Button>
					{/if}
				</li>
			{/each}
			{#if sorted.length > visibleRows}
				<li class="px-4 py-2 text-xs text-muted-foreground">
					and {(sorted.length - visibleRows).toLocaleString('en')} more
				</li>
			{/if}
		</ul>
	{/if}
</section>
