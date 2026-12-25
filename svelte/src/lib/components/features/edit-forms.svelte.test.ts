import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { AlbumSummary, SongReadable } from '$lib/ipc';
import CreateAlbumCard from './create-album-card.svelte';
import CreateSongCard from './create-song-card.svelte';

const { services } = vi.hoisted(() => ({ services: {} as Record<string, unknown> }));
vi.mock('$lib/contexts/app-services', () => ({ getAppServicesContext: () => services }));
vi.mock('$app/state', () => ({ page: { data: { artists: [], producers: [], albums: [] } } }));
vi.mock('$app/navigation', () => ({ invalidateAll: vi.fn() }));

const album = {
	id: 3,
	name: 'Old Title - Single',
	isSingle: true,
	artists: [{ id: 1, name: 'Artist' }],
	genre: 'Rap',
	year: 2020,
	artworkPath: null
} as unknown as AlbumSummary;
const song = {
	id: 7,
	name: 'Song',
	artists: [{ id: 1, name: 'Artist' }],
	producers: [],
	album,
	artworkPath: null,
	trackNumber: 1
} as unknown as SongReadable;

const ipcActions = {
	updateSong: vi.fn(async () => {}),
	writeSongMetadata: vi.fn(async () => ({ success: true })),
	updateAlbum: vi.fn(async () => {}),
	writeAlbumMetadata: vi.fn(async () => ({ songsFailed: 0 }))
};
let mounted: Record<string, unknown> | undefined;

const settle = async () => {
	await new Promise((resolve) => setTimeout(resolve, 50));
	flushSync();
};

async function open(card: unknown, props: Record<string, unknown>) {
	mounted = mount(card as Component<Record<string, unknown>>, {
		target: document.body,
		props: { open: true, ...props }
	});
	await settle();
}

async function save(values: Record<string, string>) {
	for (const [id, value] of Object.entries(values)) {
		const input = document.querySelector<HTMLInputElement>(`#${id}`)!;
		input.value = value;
		input.dispatchEvent(new Event('input', { bubbles: true }));
	}
	flushSync();
	document
		.querySelector('form')!
		.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
	await settle();
}

beforeEach(() => {
	vi.clearAllMocks();
	services.ipcActions = ipcActions;
	services.runtimeErrors = { notify: vi.fn() };
});

afterEach(async () => {
	if (mounted) await unmount(mounted);
	mounted = undefined;
	document.body.innerHTML = '';
});

it('saves only the fields of a song that the user changed', async () => {
	await open(CreateSongCard, { song: { ...song, album: { ...album, isSingle: false } } });
	await save({ name: 'New' });
	expect(ipcActions.updateSong).toHaveBeenCalledExactlyOnceWith({ id: 7, name: 'New' });
});

it('clears a track number', async () => {
	await open(CreateSongCard, { song: { ...song, album: { ...album, isSingle: false } } });
	await save({ 'track-number': '' });
	expect(ipcActions.updateSong).toHaveBeenCalledExactlyOnceWith({ id: 7, trackNumber: 0 });
});

it('renames a single only with its song', async () => {
	await open(CreateSongCard, { song });
	await save({});
	expect(ipcActions.updateSong).not.toHaveBeenCalled();
	await save({ name: 'New' });
	expect(ipcActions.updateSong).toHaveBeenCalledExactlyOnceWith({
		id: 7,
		name: 'New',
		albumName: 'New - Single'
	});
});

it('saves only the fields of an album that the user changed', async () => {
	await open(CreateAlbumCard, { album });
	await save({ genre: 'Jazz', year: '' });
	expect(ipcActions.updateAlbum).toHaveBeenCalledExactlyOnceWith({ id: 3, genre: 'Jazz', year: 0 });
});
