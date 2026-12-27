import { expect, it, vi } from 'vitest';
import type { SongReadable } from '$lib/ipc';
import { LibrarySongs } from './library-songs.svelte';

const list = (id: number) => [{ id }] as SongReadable[];

it('loads once per version of the library and keeps the old songs meanwhile', async () => {
	const answers: ((songs: SongReadable[]) => void)[] = [];
	const getSongsReadable = vi.fn(() => new Promise<SongReadable[]>((r) => answers.push(r)));
	const songs = new LibrarySongs({ getSongsReadable });
	const [v1, v2] = [{}, {}];

	const first = songs.load(v1, 10);
	void songs.load(v1, 10);
	expect(getSongsReadable).toHaveBeenCalledExactlyOnceWith(10, 0);
	answers[0](list(1));
	await first;
	expect(songs.all).toEqual(list(1));

	const second = songs.load(v2, 11);
	expect(songs.all).toEqual(list(1));
	answers[1](list(2));
	await second;
	expect(songs.all).toEqual(list(2));
});

it('ignores a late answer for an older version', async () => {
	const answers: ((songs: SongReadable[]) => void)[] = [];
	const songs = new LibrarySongs({
		getSongsReadable: () => new Promise((resolve) => answers.push(resolve))
	});
	const loads = [songs.load({}, 1), songs.load({}, 1)];
	answers[1](list(2));
	answers[0](list(1));
	await Promise.all(loads);
	expect(songs.all).toEqual(list(2));
});

it('can try again after a failure', async () => {
	const getSongsReadable = vi
		.fn()
		.mockRejectedValueOnce(new Error('no'))
		.mockResolvedValue(list(1));
	const songs = new LibrarySongs({ getSongsReadable });
	const version = {};
	await songs.load(version, 1);
	expect(songs.failed).toBe(true);
	await songs.load(version, 1);
	expect(songs.failed).toBe(false);
	expect(songs.all).toEqual(list(1));
});
