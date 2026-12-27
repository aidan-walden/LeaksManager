<script lang="ts">
	import EntityActionsMenu from '$lib/components/shared/entity-actions-menu.svelte';
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu/index.js';
	import CreateSongCard from '$lib/components/features/create-song-card.svelte';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import type { SongReadable } from '$lib/ipc';
	import { runAsyncAction } from '$lib/errors/async-action';
	import { invalidateAll } from '$app/navigation';
	import { toast } from 'svelte-sonner';

	let {
		song,
		onDelete
	}: {
		song: SongReadable;
		onDelete: (id: number) => void | Promise<void>;
	} = $props();
	let editingSong = $state(false);
	const { ipcActions } = getAppServicesContext();

	function onClickEdit() {
		editingSong = true;
	}

	async function onClickShowInFileExplorer() {
		await ipcActions.showInFileExplorer(song.filepath);
	}

	async function onClickUploadAgain() {
		const uploaded = await runAsyncAction(async () => {
			await ipcActions.uploadSongAgain(song.id);
			return true;
		});
		if (!uploaded) return;
		await invalidateAll();
		toast.success('The next sync uploads this song again');
	}
</script>

<EntityActionsMenu name={song.name} onEdit={onClickEdit} onDelete={() => onDelete(song.id)}>
	<DropdownMenu.Item onclick={onClickShowInFileExplorer}>Show in File Explorer</DropdownMenu.Item>
	{#if song.deletedInAppleMusic}
		<DropdownMenu.Item onclick={onClickUploadAgain}>Upload to Apple Music Again</DropdownMenu.Item>
	{/if}
</EntityActionsMenu>

{#if editingSong}
	<CreateSongCard bind:open={editingSong} {song} />
{/if}
