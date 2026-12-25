<script lang="ts">
	import SettingCheckbox from './setting-checkbox.svelte';
	import type { SettingsPanelProps } from './settings-panel';

	let { draft = $bindable() }: SettingsPanelProps = $props();
</script>

<SettingCheckbox
	id="clear-track-num"
	label="Clear track number on newly uploaded songs"
	description="Ignores the track number in each file you import."
	bind:checked={draft.clearTrackNumberOnUpload}
/>
<SettingCheckbox
	id="auto-make-singles"
	label="Automatically make songs with no album into singles"
	description="Uses the song’s name as the album in its tags, followed by “- Single”."
	bind:checked={draft.automaticallyMakeSingles}
/>
