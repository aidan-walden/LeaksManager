import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { UpgradeCandidate, UpgradeCandidates, UpgradeCheck, UpgradeList } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';
import { describeCheck, describeDownloads, describeNoCandidates, describeResult } from './format';
import { UpgradePicker } from './upgrade-picker.svelte';
import { UpgradesController } from './upgrades-controller.svelte';

const song = (songId: number, more: Partial<UpgradeCandidate> = {}) =>
	({
		songId,
		title: `Song ${songId}`,
		artist: 'Star',
		album: '',
		sheetTitle: `Song ${songId}`,
		state: 'new',
		files: 2,
		...more
	}) as UpgradeCandidate;
const songs = (...all: UpgradeCandidate[]) =>
	({ songs: all, librarySongs: 9, sheetSongs: 9, fetchedAt: 1 }) as UpgradeCandidates;
const check = (more: Partial<UpgradeCheck>) =>
	({
		state: 'idle',
		chosen: 0,
		done: 0,
		total: 0,
		files: 0,
		revision: 0,
		changes: 0,
		problems: [],
		...more
	}) as UpgradeCheck;

describe('UpgradePicker', () => {
	const ipc = {
		getUpgradeCandidates: vi.fn(),
		startUpgradeCheckOf: vi.fn(),
		startUpgradeCheck: vi.fn(),
		cancelUpgradeCheck: vi.fn(),
		getUpgrades: vi.fn()
	};
	const newPicker = () => new UpgradePicker(ipc as unknown as IpcActions);
	let picker: UpgradePicker;

	async function open(...all: UpgradeCandidate[]) {
		ipc.getUpgradeCandidates.mockResolvedValue(songs(...all));
		await picker.open();
	}
	const chosen = () => picker.chosen.map(({ songId }) => songId);

	beforeEach(() => {
		vi.resetAllMocks();
		vi.useFakeTimers();
		localStorage.clear();
		picker = newPicker();
	});
	afterEach(() => vi.useRealTimers());

	it('starts nothing by itself, and then only the chosen songs', async () => {
		await open(song(1), song(2), song(3, { files: 3 }));
		expect(chosen()).toEqual([]);
		await picker.start();
		expect(ipc.startUpgradeCheckOf).not.toHaveBeenCalled();
		picker.toggle(1, true);
		picker.toggle(3, true);
		expect(picker.files).toBe(5);
		await picker.start();
		expect(ipc.startUpgradeCheckOf.mock.calls).toEqual([[{ songIds: [1, 3], files: 5 }]]);
		expect(ipc.startUpgradeCheck).not.toHaveBeenCalled();
	});

	it('selects all that the search shows, and keeps the others', async () => {
		await open(
			song(1, { artist: 'Moon' }),
			song(2, { album: 'Moon Songs' }),
			song(3),
			song(4, { artist: 'Moon', state: 'done', files: 0 })
		);
		picker.toggle(3, true);
		picker.search = ' moon song';
		expect(picker.shown).toHaveLength(2);
		picker.hideDone = false;
		expect(picker.shown).toHaveLength(3);
		picker.toggleShown(true);
		expect(chosen()).toEqual([1, 2, 3]);
		picker.toggleShown(false);
		expect(chosen()).toEqual([3]);
		picker.search = '';
		picker.hideDone = true;
		expect(picker.shown).toHaveLength(3);
		picker.clear();
		expect(chosen()).toEqual([]);
	});

	it('keeps the selection when the list changes, without what is gone or up to date', async () => {
		await open(song(1), song(2), song(3), song(4));
		picker.toggleShown(true);
		ipc.getUpgradeCandidates.mockResolvedValue(
			songs(song(1, { title: 'Renamed' }), song(2, { state: 'done' }), song(4), song(5))
		);
		picker.refreshSoon();
		picker.refreshSoon();
		await vi.runAllTimersAsync();
		expect(ipc.getUpgradeCandidates).toHaveBeenCalledTimes(2);
		expect(chosen()).toEqual([1, 4]);
		// A song that comes back isn't selected any more.
		await open(song(1), song(2), song(3), song(4));
		expect(chosen()).toEqual([1, 4]);
	});

	it('ignores an answer that a newer one overtook', async () => {
		let answer = (_: UpgradeCandidates) => {};
		ipc.getUpgradeCandidates.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
		const first = picker.open();
		await open(song(1));
		answer(songs());
		await first;
		expect(picker.list?.songs).toHaveLength(1);
	});

	it('keeps the selection for the next start of the app', async () => {
		await open(song(1), song(2));
		picker.toggle(2, true);
		picker = newPicker();
		expect(picker.selected.size).toBe(1);
		await open(song(1), song(2));
		expect(chosen()).toEqual([2]);
		localStorage.setItem('upgrade-selection', '{broken');
		expect(newPicker().selected.size).toBe(0);
	});

	it('can load again after an error', async () => {
		ipc.getUpgradeCandidates.mockRejectedValueOnce(new Error('no'));
		await picker.open();
		expect(picker.hasFailed).toBe(true);
		await open(song(1));
		expect(picker.hasFailed).toBe(false);
	});

	describe('after a check', () => {
		beforeEach(async () => {
			await open(song(1), song(2), song(3));
			picker.toggleShown(true);
			ipc.getUpgradeCandidates.mockResolvedValue(
				songs(song(1, { state: 'done' }), song(2, { state: 'broken' }), song(3))
			);
		});

		it('leaves the rest selected if it stopped', async () => {
			await picker.afterCheck(check({ chosen: 3, finished: false }));
			expect(chosen()).toEqual([2, 3]);
			expect(picker.isOpen).toBe(true);
		});

		it('forgets links that were just tried, also when the list is closed', async () => {
			picker.toggle(3, false);
			picker.close();
			await picker.afterCheck(check({ chosen: 2, finished: true }));
			expect(picker.selected.size).toBe(0);
		});
	});

	it('says when a search only finds songs that are hidden', async () => {
		await open(song(1, { state: 'done' }), song(2));
		picker.search = 'song 1';
		expect(picker.hidesAll).toBe(true);
		picker.search = 'nothing';
		expect(picker.hidesAll).toBe(false);
	});

	it('makes way for the upgrades when a check starts, and stays away after it', async () => {
		ipc.getUpgradeCandidates.mockResolvedValue(songs(song(1), song(2)));
		ipc.getUpgrades.mockResolvedValue({ upgrades: [], check: check({}) } as unknown as UpgradeList);
		const upgrades = new UpgradesController({
			ipcActions: ipc as unknown as IpcActions,
			onLibraryChange: vi.fn(),
			isDialogOpen: () => false
		});
		await upgrades.load();
		await upgrades.picker.open();
		upgrades.picker.toggleShown(true);
		upgrades.updateCheck(check({ state: 'downloading', chosen: 2, revision: 1 }));
		expect(upgrades.picker.isOpen).toBe(false);
		ipc.getUpgradeCandidates.mockResolvedValue(songs(song(1, { state: 'done' }), song(2)));
		upgrades.updateCheck(check({ chosen: 2, revision: 2, problems: ['The host is down'] }));
		await vi.runAllTimersAsync();
		expect(upgrades.picker.isOpen).toBe(false);
		expect([...upgrades.picker.selected]).toEqual([2]);
	});

	it('takes the place of a check of all songs that waits', async () => {
		ipc.getUpgradeCandidates.mockResolvedValue(songs(song(1)));
		const upgrades = new UpgradesController({
			ipcActions: ipc as unknown as IpcActions,
			onLibraryChange: vi.fn(),
			isDialogOpen: () => false
		});
		const list = { upgrades: [], replaced: { songs: [], files: 0 } };
		ipc.getUpgrades.mockResolvedValue({
			...list,
			check: check({ state: 'waiting', revision: 1 })
		} as unknown as UpgradeList);
		await upgrades.load();
		upgrades.chooseSongs();
		expect(ipc.cancelUpgradeCheck).toHaveBeenCalledOnce();
		expect(upgrades.picker.isOpen).toBe(true);
		upgrades.updateCheck(check({ revision: 2 }));
		await vi.runAllTimersAsync();
		expect(upgrades.picker.isOpen).toBe(true);
		expect(upgrades.picker.list?.songs).toHaveLength(1);
	});
});

describe('texts about chosen songs', () => {
	it('says why there is nothing to compare', () => {
		expect(describeNoCandidates({ ...songs(), librarySongs: 0 })).toContain('no songs yet');
		expect(describeNoCandidates({ ...songs(), sheetSongs: 0 })).toContain('Open a tab');
		expect(describeNoCandidates(songs())).toContain('list no file');
		expect(describeResult(check({ chosen: 2, finished: true }), 0)).toContain('None of the chosen');
	});

	it('tells the results apart', () => {
		expect(describeResult(check({ finished: true }), 0)).toContain('No song has a better version');
		expect(describeResult(check({ chosen: 2, total: 2, finished: true }), 0)).toBe(
			'The check of 2 chosen songs is done.'
		);
		expect(describeResult(check({ chosen: 2, total: 1, finished: true }), 0)).toContain('others');
		expect(describeResult(check({ chosen: 2, total: 2 }), 0)).toContain('still selected');
		const waiting = check({ state: 'waiting', chosen: 9, total: 9, files: 20 });
		expect(describeCheck(waiting)).toContain('more files now');
	});

	it('counts files and never makes up a size', () => {
		expect([0, 1, 1200].map(describeDownloads)).toEqual([
			'Nothing to download',
			'1 file',
			'Up to 1,200 files'
		]);
	});
});
