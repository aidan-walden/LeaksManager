import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { ICloudSyncStatus, Settings } from '$lib/ipc';
import { ICloudSyncState } from '$lib/features/icloud-sync/icloud-sync-state.svelte';
import SettingsDialog from './settings-dialog.svelte';

const settings: Settings = {
	id: 1,
	clearTrackNumberOnUpload: false,
	importToAppleMusic: false,
	appleMusicMethod: 'sdk',
	automaticallyMakeSingles: false
} as Settings;

const status: ICloudSyncStatus = {
	signedIn: true,
	enabled: false,
	state: 'off',
	done: 0,
	total: 0,
	waiting: 0,
	error: null,
	syncedAt: null,
	libraryChanges: 0,
	revision: 1
};

const { services } = vi.hoisted(() => ({ services: {} as Record<string, unknown> }));
vi.mock('$lib/contexts/app-services', () => ({ getAppServicesContext: () => services }));
vi.mock('$app/state', () => ({ page: { data: { settings: { appleMusicMethod: 'sdk' } } } }));
vi.mock('$app/navigation', () => ({ invalidateAll: vi.fn() }));

const ipcActions = {
	getICloudSync: vi.fn(async () => status),
	setICloudSync: vi.fn(async (enabled: boolean) => ({ ...status, enabled, revision: 2 })),
	getAppleAccount: vi.fn(async () => ({ username: 'someone@example.com' })),
	updateSettings: vi.fn(async (input: object) => ({ ...settings, ...input }))
};

const props = $state({ editingSettings: true, settings, isMac: false });
let mounted: Record<string, unknown>;

const settle = async () => {
	await new Promise((resolve) => setTimeout(resolve, 20));
	flushSync();
};
const checkbox = (id: string) => document.getElementById(id) as HTMLButtonElement;
const isChecked = (id: string) => checkbox(id).getAttribute('aria-checked') === 'true';

beforeEach(async () => {
	vi.clearAllMocks();
	services.ipcActions = ipcActions;
	services.icloudSync = new ICloudSyncState({
		ipcActions,
		onLibraryChange: vi.fn(),
		isEditing: () => false,
		onExpired: vi.fn()
	});
	Object.assign(props, { editingSettings: true, settings });
	mounted = mount(SettingsDialog, { target: document.body, props });
	await settle();
});

afterEach(async () => {
	await unmount(mounted);
	document.body.innerHTML = '';
});

it('turns the iCloud sync on at once, and apart from saving', async () => {
	expect(checkbox('icloud-sync').disabled).toBe(false);
	checkbox('icloud-sync').click();
	await settle();
	expect(ipcActions.setICloudSync).toHaveBeenCalledExactlyOnceWith(true);
	expect(isChecked('icloud-sync')).toBe(true);
	expect(ipcActions.updateSettings).not.toHaveBeenCalled();

	const save = [...document.querySelectorAll('button')].find((b) =>
		b.textContent?.includes('Save')
	)!;
	save.click();
	await settle();
	expect(Object.keys(ipcActions.updateSettings.mock.calls[0][0]).sort()).toEqual([
		'appleMusicMethod',
		'automaticallyMakeSingles',
		'clearTrackNumberOnUpload',
		'importToAppleMusic'
	]);
	expect(ipcActions.setICloudSync).toHaveBeenCalledTimes(1);
});

it('keeps unsaved settings when songs arrive', async () => {
	checkbox('import-to-apple-music').click();
	await settle();
	expect(isChecked('import-to-apple-music')).toBe(true);
	props.settings = { ...settings }; // what a reload of the library brings
	await settle();
	expect(isChecked('import-to-apple-music')).toBe(true);
	props.settings = { ...settings, automaticallyMakeSingles: true };
	await settle();
	expect(isChecked('import-to-apple-music')).toBe(false);
});

it('forgets unsaved settings when it is closed', async () => {
	checkbox('import-to-apple-music').click();
	await settle();
	props.editingSettings = false;
	await settle();
	expect(checkbox('import-to-apple-music')).toBeNull();
	props.editingSettings = true;
	await settle();
	expect(isChecked('import-to-apple-music')).toBe(false);
});

it('cannot be turned on without an account', async () => {
	(services.icloudSync as ICloudSyncState).update({ ...status, signedIn: false, revision: 9 });
	await settle();
	expect(checkbox('icloud-sync').disabled).toBe(true);
	expect(document.body.textContent).toContain('Sign in to your Apple account first.');
});
