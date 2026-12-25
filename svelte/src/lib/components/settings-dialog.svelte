<script lang="ts">
	import { Button } from '$lib/components/ui/button/index.js';
	import * as Dialog from '$lib/components/ui/dialog/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import { Checkbox } from '$lib/components/ui/checkbox/index.js';
	import * as Select from '$lib/components/ui/select/index.js';
	import * as Tooltip from '$lib/components/ui/tooltip/index.js';
	import AppleAccount from '$lib/components/features/apple-account.svelte';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { toast } from 'svelte-sonner';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import { runAsyncAction } from '$lib/errors/async-action';
	import type { Settings } from '$lib/ipc';
	import { invalidateAll } from '$app/navigation';

	let {
		editingSettings = $bindable(),
		settings,
		isMac
	}: {
		editingSettings?: boolean;
		settings: Settings;
		isMac: boolean;
	} = $props();

	const appleMusicMethods: Record<Settings['appleMusicMethod'], string> = {
		sdk: 'Unofficial SDK',
		applescript: 'AppleScript'
	};

	let isSubmitting = $state(false);
	let clearTrackNumber = $state(settings.clearTrackNumberOnUpload);
	let autoMakeSingles = $state(settings.automaticallyMakeSingles);
	let importToAppleMusic = $state(settings.importToAppleMusic);
	let appleMusicMethod = $state(settings.appleMusicMethod);
	const { ipcActions } = getAppServicesContext();

	// sync state when settings prop changes
	$effect(() => {
		clearTrackNumber = settings.clearTrackNumberOnUpload;
		autoMakeSingles = settings.automaticallyMakeSingles;
		importToAppleMusic = settings.importToAppleMusic;
		appleMusicMethod = settings.appleMusicMethod;
	});

	async function handleSave() {
		isSubmitting = true;
		try {
			const updatedSettings = await runAsyncAction(() =>
				ipcActions.updateSettings({
					clearTrackNumberOnUpload: clearTrackNumber,
					automaticallyMakeSingles: autoMakeSingles,
					importToAppleMusic: importToAppleMusic,
					appleMusicMethod
				})
			);
			if (!updatedSettings) {
				return;
			}
			await invalidateAll();
			toast.success('Settings saved successfully');
			editingSettings = false;
		} finally {
			isSubmitting = false;
		}
	}
</script>

<Dialog.Root bind:open={editingSettings}>
	<Dialog.Content class="sm">
		<Dialog.Header>
			<Dialog.Title>Settings</Dialog.Title>
		</Dialog.Header>
		<div class="grid gap-4 py-4">
			<div class="flex items-center gap-4">
				<Checkbox
					id="clear-track-num"
					checked={clearTrackNumber}
					onCheckedChange={(checked) => (clearTrackNumber = checked === true)}
				/>
				<Label for="clear-track-num" class="text-left">
					Clear track number on newly uploaded songs
				</Label>
			</div>
			<div class="flex items-center gap-4">
				<Checkbox
					id="auto-make-singles"
					checked={autoMakeSingles}
					onCheckedChange={(checked) => (autoMakeSingles = checked === true)}
				/>
				<Label for="auto-make-singles" class="text-left">
					Automatically make songs with no album into singles
				</Label>
			</div>
			<div class="flex items-center gap-2">
				<Tooltip.Provider>
					<Tooltip.Root disabled={appleMusicMethod !== 'applescript'}>
						<Tooltip.Trigger>
							{#snippet child({ props })}
								<div class="flex items-center gap-4" {...props}>
									<Checkbox
										id="import-to-apple-music"
										checked={importToAppleMusic}
										onCheckedChange={(checked) => (importToAppleMusic = checked === true)}
									/>
									<Label for="import-to-apple-music" class="text-left">
										Import songs to Apple Music via
									</Label>
								</div>
							{/snippet}
						</Tooltip.Trigger>
						<Tooltip.Content side="top">
							Requires executing commands automatically in the terminal
						</Tooltip.Content>
					</Tooltip.Root>
				</Tooltip.Provider>
				<Select.Root type="single" bind:value={appleMusicMethod}>
					<Select.Trigger size="sm" aria-label="Apple Music import method">
						{appleMusicMethods[appleMusicMethod]}
					</Select.Trigger>
					<Select.Content>
						<Select.Item value="sdk" label={appleMusicMethods.sdk} />
						<Select.Item
							value="applescript"
							label={appleMusicMethods.applescript}
							disabled={!isMac}
						/>
					</Select.Content>
				</Select.Root>
			</div>
			{#if appleMusicMethod === 'sdk'}
				<AppleAccount />
			{/if}
		</div>
		<Dialog.Footer>
			<Button onclick={handleSave} disabled={isSubmitting}>
				{#if isSubmitting}
					<Loader2Icon class="animate-spin" />
				{/if}
				Save changes
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
