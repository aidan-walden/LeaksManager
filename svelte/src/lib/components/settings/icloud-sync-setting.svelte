<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { Progress } from '$lib/components/ui/progress/index.js';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { runAsyncAction } from '$lib/errors/async-action';
	import { describeSync } from '$lib/features/icloud-sync/icloud-sync-state.svelte';
	import SettingCheckbox from './setting-checkbox.svelte';

	const { icloudSync } = getAppServicesContext();

	const status = $derived(icloudSync.status);
	const isRunning = $derived(status?.enabled ?? false);
	const message = $derived(describeSync(status, page.data.settings?.appleMusicMethod === 'sdk'));
	const isProblem = $derived(
		isRunning && (status?.state === 'failed' || status?.state === 'expired')
	);

	onMount(() => void runAsyncAction(() => icloudSync.load()));
</script>

<!-- Not part of the draft: it takes effect at once, and saving doesn't touch it. -->
<div class="grid gap-2">
	<SettingCheckbox
		id="icloud-sync"
		label="Keep songs from my iCloud library in Leaks Manager"
		description="Downloads the songs that you uploaded yourself, and picks up later changes. Takes effect right away. Turning it off keeps all songs."
		disabled={!status?.signedIn || icloudSync.busy}
		bind:checked={
			() => isRunning, (enabled) => void runAsyncAction(() => icloudSync.setEnabled(enabled))
		}
	/>
	<div class="ml-8 grid gap-2 text-sm" class:hidden={!message} aria-live="polite">
		<p class={isProblem ? 'text-destructive' : 'text-muted-foreground'}>{message}</p>
		{#if isRunning && status?.state === 'loading'}
			<Progress value={status.done} max={status.total} aria-label="Songs from iCloud" />
		{/if}
		{#if isRunning && status?.waiting}
			<p class="text-muted-foreground">
				{status.waiting === 1 ? '1 song' : `${status.waiting} songs`} couldn't be loaded and will be
				tried again later.
			</p>
		{/if}
	</div>
</div>
