import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { UpgradePicker } from '$lib/features/upgrades/upgrade-picker.svelte';
import type { UpgradeCandidate } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';
import UpgradePickerView from './upgrade-picker.svelte';

const song = (songId: number, more: Partial<UpgradeCandidate> = {}): UpgradeCandidate => ({
	songId,
	title: `Song ${songId}`,
	artist: 'Star',
	album: 'Album',
	artworkPath: null,
	state: 'new',
	offered: false,
	yours: { path: 'a.mp3', format: 'MP3', lossless: false, kbps: 128, seconds: 180 },
	sheetTitle: `Song ${songId} (OG)`,
	sheetName: 'Tracker',
	quality: 'CD Quality',
	availability: 'Full',
	length: '3:20',
	certain: true,
	files: 1,
	...more
});

const start = vi.fn();
let view: ReturnType<typeof mount>;

async function show(...songs: UpgradeCandidate[]) {
	const picker = new UpgradePicker({
		getUpgradeCandidates: async () => ({ songs, librarySongs: 1, sheetSongs: 1, fetchedAt: null }),
		startUpgradeCheckOf: start
	} as unknown as IpcActions);
	await picker.open();
	view = mount(UpgradePickerView, {
		target: document.body,
		props: { picker, defaultThumbnail: '' }
	});
	flushSync();
	return picker;
}
const text = () => document.body.textContent!.replace(/\s+/g, ' ');
const checkbox = (title: string) =>
	document.querySelector<HTMLButtonElement>(`[aria-label="Compare ${title}"]`)!;
const compare = () =>
	[...document.querySelectorAll('button')].find((button) =>
		button.textContent?.includes('Compare selected')
	)!;

beforeEach(() => {
	localStorage.clear();
	start.mockReset();
});
afterEach(() => unmount(view));

it('shows what helps to choose, and starts with the chosen songs', async () => {
	const picker = await show(
		song(1),
		song(2, { files: 3, certain: false }),
		song(3, { state: 'done', files: 0 })
	);
	expect(text()).toContain('Star · Album');
	expect(text()).toContain('Yours: MP3, 128 kbps, 3:00.');
	expect(text()).toContain('“Song 2 (OG)” in Tracker: CD Quality, Full, 3:20');
	expect(text()).toContain('May be another song');
	expect(checkbox('Song 3')).toBeNull(); // up to date
	picker.hideDone = false;
	flushSync();
	expect(checkbox('Song 3').disabled).toBe(true);
	expect(compare().disabled).toBe(true);

	checkbox('Song 2').click();
	flushSync();
	expect(text()).toContain('1 selected. Up to 3 files to download');
	compare().click();
	expect(start).toHaveBeenCalledExactlyOnceWith({ songIds: [2], files: 3 });
});

it('only renders a part of a long list, but selects all of it', async () => {
	const picker = await show(...Array.from({ length: 3000 }, (_, i) => song(i + 1)));
	expect(document.querySelectorAll('li')).toHaveLength(50);
	expect(text()).toContain('Select all 3,000 songs');
	picker.toggleShown(true);
	flushSync();
	expect(text()).toContain('3,000 selected. Up to 3,000 files to download');
});
