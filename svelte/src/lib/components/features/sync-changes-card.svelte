<script lang="ts">
	import * as Card from '$lib/components/ui/card/index.js';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Progress } from '$lib/components/ui/progress/index.js';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { runAsyncAction } from '$lib/errors/async-action';
	import { getErrorMessage } from '$lib/errors/runtime-error';
	import { toast } from 'svelte-sonner';
	import { fly } from 'svelte/transition';

	const { syncState, icloudSync, ipcActions } = getAppServicesContext();

	async function handleSync() {
		syncState.startSync();
		const result = await runAsyncAction(
			() => ipcActions.syncSongsToAppleMusic(),
			(error) => {
				const message = getErrorMessage(error);
				syncState.finishSync(false, {
					message,
					failedCount: 0,
					totalCount: 0,
					timestamp: Date.now()
				});
			}
		);
		if (!result) {
			return;
		}

		// A sync first takes over edits from Apple Music, and songs that were edited meanwhile are
		// still unsynced.
		icloudSync.requestRefresh();

		if (result.failureCount === 0) {
			syncState.finishSync(true);

			const addedMsg = result.addedCount > 0 ? `, ${result.addedCount} added` : '';
			const updatedMsg = result.updatedCount > 0 ? `, ${result.updatedCount} updated` : '';
			toast.success(`Successfully synced ${result.successCount} songs${addedMsg}${updatedMsg}`);
			return;
		}

		syncState.finishSync(false, {
			message:
				result.results.find((song: { errorMessage?: string }) => song.errorMessage)?.errorMessage ??
				'Some songs failed to sync',
			failedCount: result.failureCount,
			totalCount: result.totalSongs,
			timestamp: result.completedAt
		});

		toast.error(`Sync completed with ${result.failureCount} errors`);
	}
</script>

{#if syncState.shouldShow}
	<div class="mb-4" transition:fly={{ y: 20, duration: 300 }}>
		<Card.Root>
			<Card.Header>
				<Card.Title>
					{syncState.hasError ? 'Sync Error' : 'Unsaved Changes'}
				</Card.Title>
			</Card.Header>
			<Card.Content>
				{#if syncState.isSyncing}
					<p>Syncing changes to Apple Music...</p>
					<Progress value={100} class="mt-2 animate-pulse" />
				{:else if syncState.hasError}
					<p class="text-destructive">{syncState.lastSyncError?.message}</p>
					<p class="mt-2 text-sm text-muted-foreground">
						{syncState.lastSyncError?.failedCount} of {syncState.lastSyncError?.totalCount} songs failed
					</p>
					<!-- TODO: future error card implementation will show detailed errors here -->
				{:else}
					<p>You have changes that have not been synced to your music provider.</p>
					<p>Would you like to sync them now?</p>
				{/if}
			</Card.Content>
			<Card.Footer class="flex-col gap-2">
				<Button type="submit" class="w-full" onclick={handleSync} disabled={syncState.isSyncing}>
					{syncState.isSyncing ? 'Syncing...' : syncState.hasError ? 'Retry Sync' : 'Sync'}
				</Button>
				<Button
					type="button"
					class="w-full"
					variant="outline"
					onclick={() => syncState.dismiss()}
					disabled={syncState.isSyncing}
				>
					Dismiss
				</Button>
			</Card.Footer>
		</Card.Root>
	</div>
{/if}
