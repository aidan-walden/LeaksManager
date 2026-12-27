import { describe, expect, it } from 'vitest';
import type { AlbumSummary, SongReadable } from '$lib/ipc';
import {
	albumHref,
	albumsHref,
	albumsOf,
	clampPage,
	fileFormat,
	readAlbumsView,
	songsWithoutAlbum,
	tracksOf
} from './library-view';

const people = (ids: number[]) => ids.map((id) => ({ id }));
const album = (id: number, artistIds: number[]) =>
	({ id, artists: people(artistIds) }) as unknown as AlbumSummary;
const song = (
	id: number,
	albumId: number | null,
	artistIds: number[],
	producerIds: number[] = [],
	more: Partial<SongReadable> = {}
) =>
	({
		id,
		name: `Song ${id}`,
		albumId,
		trackNumber: null,
		artists: people(artistIds),
		producers: people(producerIds),
		...more
	}) as unknown as SongReadable;
const ids = (items: { id: number }[]) => items.map(({ id }) => id);

describe('the URL of the Albums view', () => {
	it('is read back as it was written', () => {
		const artist = { type: 'artist', id: 3 } as const;
		const producer = { type: 'producer', id: 4 } as const;
		const read = (href: string) => readAlbumsView(new URL(href, 'http://app').searchParams);
		expect(read(albumsHref(null))).toEqual({ albumId: null, filter: null });
		expect(read(albumsHref(artist))).toEqual({ albumId: null, filter: artist });
		expect(read(albumHref(5))).toEqual({ albumId: 5, filter: null });
		expect(read(albumHref(5, producer))).toEqual({ albumId: 5, filter: producer });
		expect(read('/albums/?album=x&artist=')).toEqual({ albumId: null, filter: null });
	});
});

describe('what belongs to an artist or producer', () => {
	const albums = [album(1, [1]), album(2, [2]), album(3, [2]), album(4, [1])];
	const songs = [
		song(1, 1, [1], [9]),
		song(2, 2, [2, 1]),
		song(3, 3, [2], [9]),
		song(4, null, [1]),
		song(5, null, [2], [9])
	];

	it('has an artist’s own albums, also empty ones, and those they are a guest on', () => {
		expect(ids(albumsOf(albums, songs, { type: 'artist', id: 1 }))).toEqual([1, 2, 4]);
	});

	it('has the albums with a song by the producer, not by an artist with the same ID', () => {
		expect(ids(albumsOf(albums, songs, { type: 'producer', id: 9 }))).toEqual([1, 3]);
		expect(albumsOf(albums, songs, { type: 'producer', id: 1 })).toEqual([]);
	});

	it('has their songs without an album', () => {
		expect(ids(songsWithoutAlbum(songs, { type: 'artist', id: 1 }))).toEqual([4]);
		expect(ids(songsWithoutAlbum(songs, { type: 'producer', id: 9 }))).toEqual([5]);
	});
});

it('orders tracks by number, then those without one by name', () => {
	const songs = [
		song(1, 7, [], [], { name: 'Part 10' }),
		song(2, 7, [], [], { name: 'Part 9', trackNumber: 0 }),
		song(3, 7, [], [], { trackNumber: 12 }),
		song(4, 7, [], [], { trackNumber: 2 }),
		song(5, 8, [], [], { trackNumber: 1 })
	];
	expect(ids(tracksOf(songs, 7))).toEqual([4, 3, 2, 1]);
});

describe('clampPage', () => {
	it('keeps a page that exists', () => expect(clampPage(1, 75, 25)).toBe(1));
	it('goes back to the last page after deletions', () => expect(clampPage(2, 50, 25)).toBe(1));
	it('is the first page without songs', () => expect(clampPage(3, 0, 25)).toBe(0));
});

it('reads the format from the filename', () => {
	expect(fileFormat('uploads/songs/a.b.flac')).toBe('FLAC');
	expect(fileFormat('uploads/songs/none')).toBe('');
});
