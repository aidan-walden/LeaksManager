<script lang="ts">
	import { untrack } from 'svelte';
	import * as Dialog from '$lib/components/ui/dialog/index.js';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import type { CatalogSource } from '$lib/ipc';

	// Mount this only while it is open: the form state starts from `source`.
	let {
		source,
		onSave,
		onClose
	}: {
		source: CatalogSource;
		onSave: (mainArtist: string) => Promise<void>;
		onClose: () => void;
	} = $props();

	let mainArtist = $state(untrack(() => source.mainArtist));
	let saving = $state(false);

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		try {
			await onSave(mainArtist);
			onClose();
		} catch {
			// The failed action already showed a toast.
		} finally {
			saving = false;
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
			<Dialog.Title>Main artist</Dialog.Title>
			<Dialog.Description>
				Songs whose entry in “{source.title}” names no lead artist get this one. If it is empty,
				their artists come from the downloaded file.
			</Dialog.Description>
		</Dialog.Header>
		<form id="main-artist-form" onsubmit={submit}>
			<Input bind:value={mainArtist} aria-label="Main artist" disabled={saving} />
		</form>
		<Dialog.Footer>
			<Button variant="outline" onclick={onClose}>Cancel</Button>
			<Button type="submit" form="main-artist-form" disabled={saving}>Save</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
