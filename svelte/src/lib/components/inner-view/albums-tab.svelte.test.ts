import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { SongReadable } from '$lib/ipc';
import { LibrarySongs } from '$lib/features/library/library-songs.svelte';
import AlbumsTab from './albums-tab.svelte';

const { services, app } = vi.hoisted(() => ({
	services: {} as Record<string, unknown>,
	app: { page: { url: new URL('http://app/albums/'), data: { artists: [], albums: [] } } }
}));
vi.mock('$lib/contexts/app-services', () => ({ getAppServicesContext: () => services }));
vi.mock('$app/state', () => app);
vi.mock('$app/navigation', () => ({ invalidateAll: vi.fn(), goto: vi.fn() }));

const nova = { id: 1, name: 'Nova' };
const guest = { id: 2, name: 'Guest' };
const halogen = { id: 1, name: 'Halogen', aliases: [] };
const albums = [
	{ id: 1, name: 'Harbour', artists: [nova], artworkPath: null },
	{ id: 2, name: 'Night Bus', artists: [guest], artworkPath: null }
];
const song = (id: number, name: string, albumId: number | null, trackNumber: number | null) =>
	({
		id,
		name,
		albumId,
		trackNumber,
		filepath: 'uploads/songs/a.mp3',
		artist: 'Nova',
		artists: [nova],
		producers: id === 1 ? [halogen] : [],
		album: null,
		createdAt: 0
	}) as unknown as SongReadable;
const songs = [song(1, 'Second', 1, 2), song(2, 'First', 1, 1), song(3, 'Loose', null, null)];

const text = () => document.body.textContent!.replace(/\s+/g, ' ');
const links = () =>
	[...document.querySelectorAll('a')].map((a) => [a.textContent!.trim(), a.getAttribute('href')]);
let mounted: Record<string, unknown>;
const props = $state<Record<string, unknown>>({});

async function show(query: string) {
	app.page.url = new URL(`http://app/albums/${query}`);
	mounted = mount(AlbumsTab as never, { target: document.body, props: props as never });
	flushSync();
	await new Promise((resolve) => setTimeout(resolve, 0));
	flushSync();
}

beforeEach(() => {
	const ipcActions = { getSongsReadable: vi.fn(async () => songs), deleteAlbum: vi.fn() };
	services.ipcActions = ipcActions;
	Object.assign(props, {
		data: { albums, artists: [nova, guest], producers: [halogen], songs: [], songsCount: 3 },
		librarySongs: new LibrarySongs(ipcActions),
		defaultThumbnail: '/x.png',
		goBackTo: () => false,
		onUpload: vi.fn()
	});
});

afterEach(async () => {
	await unmount(mounted);
	document.body.innerHTML = '';
});

it('links every album to its tracks without loading all songs', async () => {
	await show('');
	expect(links()).toEqual([
		['Harbour', '/albums/?album=1'],
		['Night Bus', '/albums/?album=2']
	]);
	expect((services.ipcActions as Record<string, unknown>).getSongsReadable).not.toHaveBeenCalled();
});

it('shows an artist’s albums and their songs without an album', async () => {
	await show('?artist=1');
	expect(links()).toEqual([
		['Artists', '/artists/'],
		['Show all albums', '/albums/'],
		['Harbour', '/albums/?artist=1&album=1']
	]);
	expect(text()).toContain('1 album, 1 song without an album');
	expect(text()).toContain('Loose');
});

it('shows a producer’s albums', async () => {
	await show('?producer=1');
	expect(text()).toContain('Albums produced by Halogen');
	expect(links()[2]).toEqual(['Harbour', '/albums/?producer=1&album=1']);
});

it('shows all tracks of an album in order, and the way back', async () => {
	await show('?producer=1&album=1');
	expect(
		[...document.querySelectorAll('tbody button .font-medium')].map((e) => e.textContent)
	).toEqual(['First', 'Second']);
	expect(links()).toEqual([
		['Producers', '/producers/'],
		['Halogen', '/albums/?producer=1']
	]);
});

it('says when what it shows is gone', async () => {
	await show('?artist=1&album=1');
	props.data = { albums: [], artists: [], producers: [], songs: [], songsCount: 0 };
	flushSync();
	expect(text()).toContain('This album is no longer in your library.');
	expect(links()).toEqual([['Back to Albums', '/albums/']]);
	await unmount(mounted);
	await show('?artist=1');
	expect(text()).toContain('This artist is no longer in your library.');
	expect(links()).toEqual([['Back to Artists', '/artists/']]);
});
