import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { ICloudSyncStatus, SongReadable } from '$lib/ipc';
import { ICloudSyncState, isEditing } from '$lib/features/icloud-sync/icloud-sync-state.svelte';
import SongRowActions from './song-row-actions.svelte';

const { services } = vi.hoisted(() => ({ services: {} as Record<string, unknown> }));
vi.mock('$lib/contexts/app-services', () => ({ getAppServicesContext: () => services }));
vi.mock('$app/state', () => ({ page: { data: { artists: [], producers: [], albums: [] } } }));
vi.mock('$app/navigation', () => ({ invalidateAll: vi.fn() }));

const song = {
	id: 7,
	name: 'Song',
	artist: 'Artist',
	filepath: 'uploads/songs/song.mp3',
	artists: [],
	producers: [],
	album: null,
	artworkPath: null,
	trackNumber: null,
	deletedInAppleMusic: false
} as unknown as SongReadable;

const ipcActions = { uploadSongAgain: vi.fn(async () => {}) };
const props = $state({ song, onDelete: vi.fn() });
let mounted: Record<string, unknown>;

const settle = async () => {
	await new Promise((resolve) => setTimeout(resolve, 50));
	flushSync();
};
const menuItem = (label: string) =>
	[...document.querySelectorAll<HTMLElement>('[role=menuitem]')].find(
		(item) => item.textContent?.trim() === label
	);
const openMenu = async () => {
	document.querySelector('button')!.click();
	await settle();
};

beforeEach(async () => {
	vi.clearAllMocks();
	services.ipcActions = ipcActions;
	props.song = song;
	mounted = mount(SongRowActions, { target: document.body, props });
	await settle();
});

afterEach(async () => {
	vi.useRealTimers();
	await unmount(mounted);
	document.body.innerHTML = '';
});

it('keeps the song form open while songs arrive, and refreshes after it', async () => {
	const onLibraryChange = vi.fn();
	const sync = new ICloudSyncState({
		ipcActions: { getICloudSync: vi.fn(), setICloudSync: vi.fn() },
		onLibraryChange,
		isEditing,
		onExpired: vi.fn()
	});
	await openMenu();
	menuItem('Edit')!.click();
	await settle();
	await vi.waitFor(() => expect(document.querySelector('[role=menu]')).toBeNull());
	expect(document.querySelector<HTMLInputElement>('#name')?.value).toBe('Song');

	vi.useFakeTimers();
	sync.update({ state: 'loading', libraryChanges: 1, revision: 1 } as ICloudSyncStatus);
	vi.advanceTimersByTime(10_000);
	expect(onLibraryChange).not.toHaveBeenCalled();

	const cancel = [...document.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === 'Cancel'
	)!;
	cancel.click();
	await vi.advanceTimersByTimeAsync(5000);
	expect(document.querySelector('#name')).toBeNull();
	expect(onLibraryChange).toHaveBeenCalledTimes(1);
});

it('offers to upload only songs that were deleted in Apple Music', async () => {
	const label = 'Upload to Apple Music Again';
	await openMenu();
	expect(menuItem('Edit')).toBeDefined();
	expect(menuItem(label)).toBeUndefined();
	props.song = { ...song, deletedInAppleMusic: true };
	await settle();
	menuItem(label)!.click();
	await settle();
	expect(ipcActions.uploadSongAgain).toHaveBeenCalledExactlyOnceWith(7);
});
