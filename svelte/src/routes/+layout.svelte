<script lang="ts">
	import '../app.css';
	import favicon from '$lib/assets/favicon.svg';
	import { setAppServicesContext } from '$lib/contexts/app-services';
	import { RuntimeErrorNotifier } from '$lib/errors/runtime-error';
	import { ICloudSyncState } from '$lib/features/icloud-sync/icloud-sync-state.svelte';
	import { Events } from '@wailsio/runtime';
	import { keepWebviewOnApp, type ICloudSyncStatus } from '$lib/ipc';
	import { createIpcActions } from '$lib/services/ipc-actions.svelte';
	import { SyncState } from '$lib/stores/sync.svelte';
	import { ModeWatcher } from 'mode-watcher';
	import Toaster from '$lib/components/ui/sonner/sonner.svelte';
	import { invalidateAll } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import { onMount } from 'svelte';
	import type { Snippet } from 'svelte';

	let { children }: { children?: Snippet } = $props();
	const syncState = new SyncState();
	const runtimeErrors = new RuntimeErrorNotifier();
	const ipcActions = createIpcActions(runtimeErrors);

	const icloudSync = new ICloudSyncState({
		ipcActions,
		onLibraryChange: () => invalidateAll(),
		isEditing: () => document.querySelector('[role=dialog], [role=menu]') !== null,
		onExpired: (message) => toast.error('The iCloud sync stopped', { description: message })
	});

	setAppServicesContext({ syncState, icloudSync, runtimeErrors, ipcActions });

	onMount(keepWebviewOnApp);

	onMount(() =>
		Events.On('icloud-sync', ({ data }: { data: ICloudSyncStatus }) => icloudSync.update(data))
	);

	onMount(() => {
		const onError = (event: ErrorEvent) => {
			runtimeErrors.notify(event.error ?? event.message, 'Unexpected runtime error');
		};
		const onUnhandledRejection = (event: PromiseRejectionEvent) => {
			runtimeErrors.notify(event.reason, 'Unhandled promise rejection');
		};

		window.addEventListener('error', onError);
		window.addEventListener('unhandledrejection', onUnhandledRejection);

		return () => {
			window.removeEventListener('error', onError);
			window.removeEventListener('unhandledrejection', onUnhandledRejection);
		};
	});
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
</svelte:head>

<ModeWatcher />
<Toaster />
{@render children?.()}
