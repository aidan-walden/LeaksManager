import type { Settings } from '$lib/ipc';

// What the dialog edits. Nothing here reaches the backend until "Save changes".
export type SettingsDraft = Omit<Settings, 'id' | 'updatedAt'>;

export type SettingsPanelProps = {
	draft: SettingsDraft;
	isMac: boolean;
};
