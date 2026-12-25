import { describe, expect, it } from 'vitest';
import type { CatalogDownload, CatalogSong } from '$lib/ipc';
import { downloadAllLabel, formatAge, plural, progressOf, songState } from './format';

describe('formatAge', () => {
	it.each([
		[5, 'just now'],
		[-60, 'just now'],
		[90, '1 minute ago'],
		[7200, '2 hours ago'],
		[86400, 'yesterday'],
		[86400 * 3, '3 days ago']
	])('%i seconds', (seconds, want) => {
		expect(formatAge(1000 - seconds, 1000_000)).toBe(want);
	});
});

it('only shows progress when the size is known', () => {
	expect(progressOf({ received: 5, total: 0 } as CatalogDownload)).toBeNull();
	expect(progressOf({ received: 5, total: 10 } as CatalogDownload)).toBe(50);
	expect(progressOf({ received: 11, total: 10 } as CatalogDownload)).toBe(100);
});

it('tells what can be done with a song', () => {
	const link = (downloadable: boolean) => ({ url: 'https://x', host: 'x', downloadable });
	const state = (librarySongId: number | null, ...links: CatalogSong['links']) =>
		songState({ librarySongId, links } as CatalogSong);
	expect(state(1, link(true))).toBe('inLibrary');
	expect(state(null, link(false), link(true))).toBe('downloadable');
	expect(state(null, link(false))).toBe('browserOnly');
	expect(state(null)).toBe('noLink');
});

it('pluralises', () => {
	expect([downloadAllLabel(1), downloadAllLabel(1200)]).toEqual([
		'Download 1 song',
		'Download all 1,200 songs'
	]);
	expect([plural(1, 'song'), plural(2235, 'song')]).toEqual(['1 song', '2,235 songs']);
});
