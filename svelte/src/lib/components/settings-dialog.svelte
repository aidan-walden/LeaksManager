<script lang="ts">
	import type { Component } from 'svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import * as Dialog from '$lib/components/ui/dialog/index.js';
	import * as Tabs from '$lib/components/ui/tabs/index.js';
	import AppleMusicSettings from '$lib/components/settings/apple-music-settings.svelte';
	import GeneralSettings from '$lib/components/settings/general-settings.svelte';
	import type { SettingsDraft, SettingsPanelProps } from '$lib/components/settings/settings-panel';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { toast } from 'svelte-sonner';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import MusicIcon from '@lucide/svelte/icons/music';
	import Settings2Icon from '@lucide/svelte/icons/settings-2';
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

	type Category = {
		id: string;
		label: string;
		icon: Component;
		panel: Component<SettingsPanelProps, object, 'draft'>;
	};

	const categories: Category[] = [
		{ id: 'general', label: 'General', icon: Settings2Icon, panel: GeneralSettings },
		{ id: 'apple-music', label: 'Apple Music', icon: MusicIcon, panel: AppleMusicSettings }
	];

	const toDraft = ({
		clearTrackNumberOnUpload,
		automaticallyMakeSingles,
		importToAppleMusic,
		appleMusicMethod
	}: Settings): SettingsDraft => ({
		clearTrackNumberOnUpload,
		automaticallyMakeSingles,
		importToAppleMusic,
		appleMusicMethod
	});

	let category = $state(categories[0].id);
	let isSubmitting = $state(false);
	let draft = $state(toDraft(settings));
	const { ipcActions } = getAppServicesContext();

	// Every reload of the library brings a new settings object, which must not discard what the
	// user is changing. So only follow when a value is different, or when the dialog opens.
	const saved = $derived(JSON.stringify(toDraft(settings)));
	$effect(() => {
		if (editingSettings) draft = JSON.parse(saved);
	});

	async function handleSave() {
		isSubmitting = true;
		try {
			const updatedSettings = await runAsyncAction(() =>
				ipcActions.updateSettings($state.snapshot(draft))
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
	<Dialog.Content
		class="block h-[min(32rem,calc(100dvh-2rem))] overflow-hidden p-0 sm:max-w-[min(48rem,calc(100%-2rem))]"
	>
		<Tabs.Root bind:value={category} orientation="vertical" class="h-full flex-row gap-0">
			<div
				class="flex w-36 shrink-0 flex-col gap-4 overflow-y-auto border-r bg-sidebar p-3 text-sidebar-foreground sm:w-52"
			>
				<Dialog.Title class="px-2 pt-2">Settings</Dialog.Title>
				<Tabs.List
					aria-label="Settings categories"
					class="flex h-auto w-full flex-col items-stretch justify-start gap-1 bg-transparent p-0"
				>
					{#each categories as { id, label, icon: Icon } (id)}
						<Tabs.Trigger
							value={id}
							class="h-9 flex-none justify-start gap-2 text-sidebar-foreground/70 hover:text-sidebar-accent-foreground data-[state=active]:bg-sidebar-accent data-[state=active]:text-sidebar-accent-foreground data-[state=active]:shadow-none dark:text-sidebar-foreground/70 dark:hover:text-sidebar-accent-foreground dark:data-[state=active]:border-transparent dark:data-[state=active]:bg-sidebar-accent dark:data-[state=active]:text-sidebar-accent-foreground"
						>
							<Icon />
							{label}
						</Tabs.Trigger>
					{/each}
				</Tabs.List>
			</div>
			<div class="flex min-w-0 flex-1 flex-col">
				<!-- Tabs.Content hides an inactive panel but keeps it mounted. AppleAccount relies on
				that: it cancels a half-finished sign-in when it unmounts, which should happen when the
				dialog closes and not when the category changes. -->
				{#each categories as { id, label, panel: Panel } (id)}
					<Tabs.Content
						value={id}
						class="flex min-h-0 flex-col focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset"
					>
						<h3 class="py-5 pr-12 pl-4 text-lg leading-none font-semibold sm:pl-6">{label}</h3>
						<div class="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 pt-1 pb-6 sm:px-6">
							<Panel bind:draft {isMac} />
						</div>
					</Tabs.Content>
				{/each}
				<Dialog.Footer class="border-t px-4 py-3 sm:px-6">
					<Button onclick={handleSave} disabled={isSubmitting}>
						{#if isSubmitting}
							<Loader2Icon class="animate-spin" />
						{/if}
						Save changes
					</Button>
				</Dialog.Footer>
			</div>
		</Tabs.Root>
	</Dialog.Content>
</Dialog.Root>
