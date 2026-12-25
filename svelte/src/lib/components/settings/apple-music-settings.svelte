<script lang="ts">
	import AppleAccount from '$lib/components/features/apple-account.svelte';
	import * as Select from '$lib/components/ui/select/index.js';
	import ICloudSyncSetting from './icloud-sync-setting.svelte';
	import SettingCheckbox from './setting-checkbox.svelte';
	import type { SettingsDraft, SettingsPanelProps } from './settings-panel';

	let { draft = $bindable(), isMac }: SettingsPanelProps = $props();

	const methods: Record<SettingsDraft['appleMusicMethod'], { label: string; description: string }> =
		{
			sdk: {
				label: 'Unofficial SDK',
				description: 'Sync uploads songs straight to your iCloud Music Library.'
			},
			applescript: {
				label: 'AppleScript',
				description: 'Sync adds songs through the Music app on this Mac.'
			}
		};
</script>

<SettingCheckbox
	id="import-to-apple-music"
	label="Import songs to Apple Music via"
	description={methods[draft.appleMusicMethod].description}
	tooltip={draft.appleMusicMethod === 'applescript'
		? 'Requires executing commands automatically in the terminal'
		: undefined}
	bind:checked={draft.importToAppleMusic}
>
	<Select.Root type="single" bind:value={draft.appleMusicMethod}>
		<Select.Trigger size="sm" aria-label="Apple Music import method">
			{methods[draft.appleMusicMethod].label}
		</Select.Trigger>
		<Select.Content>
			<Select.Item value="sdk" label={methods.sdk.label} />
			<Select.Item value="applescript" label={methods.applescript.label} disabled={!isMac} />
		</Select.Content>
	</Select.Root>
</SettingCheckbox>
{#if draft.appleMusicMethod === 'sdk'}
	<AppleAccount />
	<ICloudSyncSetting />
{/if}
