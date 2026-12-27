import type { AlbumSummary, SongReadable } from '$lib/ipc';

export type LibraryFilter = { type: 'artist' | 'producer'; id: number };

// What the Albums view shows: one album, the albums of one artist or producer, or all of them.
// It is in the URL's query and not in its path, because another route would mount the views
// again and lose the imports and downloads that they are busy with.
export type AlbumsView = { albumId: number | null; filter: LibraryFilter | null };

export function readAlbumsView(params: URLSearchParams): AlbumsView {
	const id = (name: string) => Number(params.get(name)) || null;
	const artistId = id('artist');
	const producerId = id('producer');
	return {
		albumId: id('album'),
		filter: artistId
			? { type: 'artist', id: artistId }
			: producerId
				? { type: 'producer', id: producerId }
				: null
	};
}

export function albumsHref(filter: LibraryFilter | null): string {
	return filter ? `/albums/?${filter.type}=${filter.id}` : '/albums/';
}

export function albumHref(albumId: number, filter: LibraryFilter | null = null): string {
	return `${albumsHref(filter)}${filter ? '&' : '?'}album=${albumId}`;
}

function songMatches(song: SongReadable, { type, id }: LibraryFilter): boolean {
	const people = type === 'artist' ? song.artists : song.producers;
	return people.some((person) => person.id === id);
}

// An artist's albums are those that are theirs and those with a song that they are on. A
// producer's are those with a song that they produced.
export function albumsOf(
	albums: AlbumSummary[],
	songs: SongReadable[],
	filter: LibraryFilter
): AlbumSummary[] {
	const withSong = new Set(songs.filter((song) => songMatches(song, filter)).map((s) => s.albumId));
	return albums.filter(
		(album) =>
			withSong.has(album.id) ||
			(filter.type === 'artist' && album.artists.some((artist) => artist.id === filter.id))
	);
}

export function songsWithoutAlbum(songs: SongReadable[], filter: LibraryFilter): SongReadable[] {
	return songs.filter((song) => song.albumId === null && songMatches(song, filter));
}

// The songs of an album in its order. Those without a track number come last, by name.
export function tracksOf(songs: SongReadable[], albumId: number): SongReadable[] {
	const position = (song: SongReadable) => song.trackNumber || Number.MAX_SAFE_INTEGER;
	return songs
		.filter((song) => song.albumId === albumId)
		.sort(
			(a, b) =>
				position(a) - position(b) ||
				a.name.localeCompare(b.name, undefined, { numeric: true }) ||
				a.id - b.id
		);
}

export function clampPage(page: number, count: number, perPage: number): number {
	return Math.min(page, Math.max(Math.ceil(count / perPage) - 1, 0));
}

// The format of a song's file, such as "MP3".
export function fileFormat(filepath: string): string {
	return /\.([a-z0-9]{1,5})$/i.exec(filepath)?.[1].toUpperCase() ?? '';
}
