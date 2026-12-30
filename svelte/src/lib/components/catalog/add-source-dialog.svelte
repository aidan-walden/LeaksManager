<script lang="ts">
	import * as Dialog from '$lib/components/ui/dialog/index.js';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import type { CatalogController } from '$lib/features/catalog/catalog-controller.svelte';
	import { plural } from '$lib/features/catalog/format';
	import type { CatalogPreview } from '$lib/ipc';

	// Mount this only while it is open, so that it starts empty.
	let { catalog, onClose }: { catalog: CatalogController; onClose: () => void } = $props();

	const { ipcActions } = getAppServicesContext();

	let url = $state('');
	let mainArtist = $state('');
	let preview = $state.raw<CatalogPreview | null>(null);
	let problem = $state<string | null>(null);
	let loading = $state(false);

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		loading = true;
		problem = null;
		try {
			if (!preview) {
				const found = await ipcActions.previewCatalogSource(url);
				if (found.problem) {
					problem = found.problem.message;
				} else {
					preview = found;
					mainArtist = found.mainArtist;
				}
				return;
			}
			const failure = await catalog.addSource(url, mainArtist);
			if (failure) {
				problem = failure.message;
			} else {
				onClose();
			}
		} catch {
			// The failed action already showed a toast.
		} finally {
			loading = false;
		}
	}
</script>

<Dialog.Root
	bind:open={
		() => true,
		(open) => {
			if (!open) onClose();
		}
	}
>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>Add a source</Dialog.Title>
			<Dialog.Description>
				Paste the link of a Google Sheets tracker that anyone with the link can view, or
				https://juicewrldapi.com/ for the Juice WRLD API.
			</Dialog.Description>
		</Dialog.Header>
		<form id="add-sheet-form" class="flex flex-col gap-4" onsubmit={submit}>
			<div class="grid gap-2">
				<Label for="sheet-url">Link</Label>
				<Input
					id="sheet-url"
					bind:value={url}
					placeholder="https://docs.google.com/spreadsheets/d/..."
					required
					disabled={loading}
					oninput={() => {
						preview = null;
						problem = null;
					}}
				/>
			</div>
			{#if preview}
				<div class="rounded-md border p-3 text-sm">
					<p class="font-medium">{preview.title}</p>
					<p class="text-xs text-muted-foreground">{plural(preview.tabCount, 'tab')}</p>
				</div>
				<div class="grid gap-2">
					<Label for="main-artist">Main artist</Label>
					<Input id="main-artist" bind:value={mainArtist} disabled={loading} />
					<p class="text-xs text-muted-foreground">
						Songs whose entry names no lead artist get this one. Leave it empty if the source covers
						several artists.
					</p>
				</div>
			{/if}
			{#if problem}
				<p class="text-sm text-destructive" role="alert">{problem}</p>
			{/if}
		</form>
		<Dialog.Footer>
			<Button variant="outline" onclick={onClose}>Cancel</Button>
			<Button type="submit" form="add-sheet-form" disabled={loading || url.trim() === ''}>
				{#if preview}
					{loading ? 'Reading the songs...' : 'Add'}
				{:else}
					{loading ? 'Checking...' : 'Continue'}
				{/if}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
