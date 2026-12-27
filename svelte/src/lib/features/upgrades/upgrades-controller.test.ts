import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Upgrade, UpgradeCheck, UpgradeList } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';
import { describeCheck, describeFile, upgradeWarnings } from './format';
import { UpgradesController } from './upgrades-controller.svelte';

const toasts = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn() }));
vi.mock('svelte-sonner', () => ({ toast: toasts }));

const upgrade = (id: number, more: Partial<Upgrade> = {}) =>
	({
		id,
		songId: id,
		revision: 'a',
		title: `Song ${id}`,
		certainty: 'confirmed',
		reasons: [],
		drawbacks: [],
		notes: [],
		decision: null,
		asked: false,
		theirs: { path: 'uploads/catalog/x.mp3' },
		canTag: true,
		icloud: '',
		inMusicApp: false,
		...more
	}) as unknown as Upgrade;
const check = (revision: number, changes: number, more: Partial<UpgradeCheck> = {}) =>
	({ revision, changes, state: 'idle', done: 0, total: 0, problems: [], ...more }) as UpgradeCheck;
const list = (status: UpgradeCheck, ...upgrades: Upgrade[]) =>
	({ check: status, upgrades, replaced: { songs: [], files: 0 } }) as unknown as UpgradeList;

describe('UpgradesController', () => {
	const ipc = {
		getUpgrades: vi.fn(),
		applyUpgrades: vi.fn(),
		useFileForUpgrade: vi.fn(),
		undoUpgrade: vi.fn(),
		dismissUpgrades: vi.fn(),
		decideUpgradesLater: vi.fn()
	};
	const onLibraryChange = vi.fn();
	const isDialogOpen = vi.fn();
	let upgrades: UpgradesController;

	beforeEach(() => {
		vi.resetAllMocks();
		vi.useFakeTimers();
		upgrades = new UpgradesController({
			ipcActions: ipc as unknown as IpcActions,
			onLibraryChange,
			isDialogOpen
		});
	});
	afterEach(() => vi.useRealTimers());

	it('selects nothing by itself and only counts confirmed ones as such', async () => {
		ipc.getUpgrades.mockResolvedValue(
			list(check(1, 1), upgrade(1), upgrade(2, { certainty: 'tradeoff' }))
		);
		await upgrades.load();
		expect(upgrades.chosen).toEqual([]);
		expect(upgrades.confirmed.map(({ id }) => id)).toEqual([1]);
	});

	it('loads the list again, once, after events with changes', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1)));
		await upgrades.load();
		upgrades.updateCheck(check(2, 1, { state: 'downloading' }));
		await vi.runAllTimersAsync();
		expect(ipc.getUpgrades).toHaveBeenCalledTimes(1);
		ipc.getUpgrades.mockResolvedValue(list(check(4, 3), upgrade(1)));
		upgrades.updateCheck(check(3, 2));
		upgrades.updateCheck(check(4, 3));
		await vi.runAllTimersAsync();
		expect(ipc.getUpgrades).toHaveBeenCalledTimes(2);
		expect(upgrades.list?.upgrades).toHaveLength(1);
	});

	it('ignores what arrives late', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(5, 5), upgrade(1)));
		await upgrades.load();
		upgrades.updateCheck(check(4, 4, { state: 'downloading' }));
		expect(upgrades.isChecking).toBe(false);
		ipc.getUpgrades.mockResolvedValue(list(check(3, 3)));
		await upgrades.load();
		expect(upgrades.list?.upgrades).toHaveLength(1);
	});

	it('forgets a selected offer that is gone', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1), upgrade(1), upgrade(2)));
		await upgrades.load();
		upgrades.toggle(1, true);
		upgrades.toggle(2, true);
		ipc.getUpgrades.mockResolvedValue(list(check(2, 2), upgrade(2)));
		await upgrades.load();
		expect([...upgrades.selected]).toEqual([2]);
	});

	it('forgets a selected offer that is another one now', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1), upgrade(1), upgrade(2)));
		await upgrades.load();
		upgrades.toggle(1, true);
		upgrades.toggle(2, true);
		ipc.getUpgrades.mockResolvedValue(
			list(check(2, 2), upgrade(1, { revision: 'b', certainty: 'tradeoff' }), upgrade(2))
		);
		await upgrades.load();
		expect([...upgrades.selected]).toEqual([2]);
	});

	it('has something to do as long as there are offers or old files', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1)));
		await upgrades.load();
		expect(upgrades.hasLeftovers).toBe(false);
		ipc.getUpgrades.mockResolvedValue({ ...list(check(2, 2)), replaced: { songs: [], files: 1 } });
		await upgrades.load();
		expect(upgrades.hasLeftovers).toBe(true);
	});

	it('applies, reports what failed, and refreshes the library', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1)));
		ipc.applyUpgrades.mockResolvedValue({ applied: 1, failures: [{ title: 'B', error: 'gone' }] });
		await upgrades.apply([upgrade(1), upgrade(2)]);
		expect(ipc.applyUpgrades).toHaveBeenCalledWith([
			{ id: 1, revision: 'a' },
			{ id: 2, revision: 'a' }
		]);
		expect(toasts.success).toHaveBeenCalledWith('Upgraded 1 song');
		expect(toasts.error.mock.calls[0][1].description).toBe('B: gone');
		expect(onLibraryChange).toHaveBeenCalledTimes(1);
	});

	it('says when an undo leaves two versions in Apple Music', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1)));
		ipc.undoUpgrade.mockResolvedValue(false);
		await upgrades.undo(3);
		expect(ipc.undoUpgrade).toHaveBeenCalledWith(3);
		expect(toasts.warning).not.toHaveBeenCalled();
		ipc.undoUpgrade.mockResolvedValue(true);
		await upgrades.undo(3);
		expect(toasts.warning.mock.calls[0][0]).toContain('twice');
	});

	it('does nothing else while it is busy, and recovers from an error', async () => {
		ipc.getUpgrades.mockResolvedValue(list(check(1, 1)));
		let fail = (_: Error) => {};
		ipc.useFileForUpgrade.mockReturnValue(new Promise((_, reject) => (fail = reject)));
		const first = upgrades.useFile(upgrade(1), new File([], 'a'));
		await upgrades.apply([upgrade(1)]);
		expect(ipc.applyUpgrades).not.toHaveBeenCalled();
		fail(new Error('wrong file'));
		await first;
		expect(upgrades.busy).toBe(false);
	});
});

// Each file of these is better in some way.
const toChoose = (id: number, more: Partial<Upgrade> = {}) =>
	upgrade(id, {
		certainty: 'uncertain',
		decision: {
			yours: { pluses: [], minuses: [] },
			theirs: { pluses: [], minuses: [] },
			extras: []
		},
		...more
	});

describe('choosing between two files', () => {
	const ipc = {
		getUpgrades: vi.fn(),
		applyUpgrades: vi.fn(),
		dismissUpgrades: vi.fn(),
		decideUpgradesLater: vi.fn()
	};
	const isDialogOpen = vi.fn();
	let upgrades: UpgradesController;
	const shown = () => upgrades.choice?.upgrade.id;
	const has = (changes: number, ...offers: Upgrade[]) =>
		ipc.getUpgrades.mockResolvedValue(list(check(changes, changes, { finished: true }), ...offers));

	beforeEach(() => {
		vi.resetAllMocks();
		vi.useFakeTimers();
		isDialogOpen.mockReturnValue(false);
		ipc.dismissUpgrades.mockResolvedValue(undefined);
		ipc.decideUpgradesLater.mockResolvedValue(undefined);
		ipc.applyUpgrades.mockResolvedValue({ applied: 1, failures: [] });
		upgrades = new UpgradesController({
			ipcActions: ipc as unknown as IpcActions,
			onLibraryChange: () => {},
			isDialogOpen
		});
	});
	afterEach(() => vi.useRealTimers());

	it('asks when the view opens, only about what the user has not seen', async () => {
		has(1, upgrade(1), toChoose(2, { asked: true }), toChoose(3), toChoose(4));
		await upgrades.load();
		expect(upgrades.choosing).toBeNull();
		upgrades.enter();
		expect(upgrades.choosing?.ids).toEqual([3, 4]);
		expect(upgrades.decisions.map(({ id }) => id)).toEqual([2, 3, 4]);
	});

	it('asks when the list comes after the view', async () => {
		has(1, toChoose(1));
		upgrades.enter();
		expect(upgrades.choosing).toBeNull();
		await upgrades.load();
		expect(shown()).toBe(1);
	});

	it('asks after a check, with its whole list, and not in the middle of it', async () => {
		has(1);
		await upgrades.load();
		upgrades.enter();
		upgrades.updateCheck(check(2, 1, { state: 'downloading' }));
		has(3, toChoose(1));
		upgrades.updateCheck(check(3, 3, { state: 'downloading' }));
		ipc.getUpgrades.mockResolvedValue(list(check(3, 3, { state: 'downloading' }), toChoose(1)));
		await vi.runAllTimersAsync();
		expect(upgrades.decisions).toHaveLength(1);
		expect(upgrades.choosing).toBeNull();
		has(5, toChoose(1), toChoose(2));
		upgrades.updateCheck(check(5, 5, { finished: true }));
		expect(upgrades.choosing).toBeNull();
		await vi.runAllTimersAsync();
		expect(upgrades.choosing?.ids).toEqual([1, 2]);
	});

	it('waits for the next visit if the check finished elsewhere, or was cancelled', async () => {
		has(1);
		await upgrades.load();
		const leave = upgrades.enter();
		upgrades.updateCheck(check(2, 1, { state: 'downloading' }));
		has(3, toChoose(1));
		upgrades.updateCheck(check(3, 3, { finished: false }));
		await vi.runAllTimersAsync();
		expect(upgrades.choosing).toBeNull();
		leave();
		upgrades.updateCheck(check(4, 3, { state: 'downloading' }));
		upgrades.updateCheck(check(5, 3, { finished: true }));
		expect(upgrades.choosing).toBeNull();
		upgrades.enter();
		expect(shown()).toBe(1);
	});

	it('never covers another dialog', async () => {
		has(1, toChoose(1));
		await upgrades.load();
		isDialogOpen.mockReturnValue(true);
		const leave = upgrades.enter();
		await vi.advanceTimersByTimeAsync(3000);
		expect(upgrades.choosing).toBeNull();
		isDialogOpen.mockReturnValue(false);
		await vi.advanceTimersByTimeAsync(1000);
		expect(shown()).toBe(1);
		leave();
		expect(upgrades.choosing).toBeNull();
	});

	it('goes through all answers one by one', async () => {
		const all = [toChoose(1), toChoose(2), toChoose(3)];
		has(1, ...all);
		await upgrades.load();
		upgrades.enter();
		has(2, ...all.slice(1));
		await upgrades.keepMine();
		expect(ipc.dismissUpgrades).toHaveBeenCalledWith([{ id: 1, revision: 'a' }]);
		expect(shown()).toBe(2);
		has(3, all[2]);
		await upgrades.useTheirs();
		expect(ipc.applyUpgrades).toHaveBeenCalledWith([{ id: 2, revision: 'a' }]);
		expect(shown()).toBe(3);
		upgrades.decideLater();
		expect(ipc.decideUpgradesLater).toHaveBeenCalledWith([{ id: 3, revision: 'a' }]);
		expect(upgrades.choosing).toBeNull();
	});

	it('leaves the rest unasked when the user closes it in the middle', async () => {
		has(1, toChoose(1), toChoose(2), toChoose(3));
		await upgrades.load();
		const leave = upgrades.enter();
		upgrades.decideLater();
		upgrades.stopChoosing();
		expect(ipc.decideUpgradesLater.mock.calls.map(([[{ id }]]) => id)).toEqual([1, 2]);
		// It doesn't come back by itself, not even when the list loads again.
		await upgrades.load();
		expect(upgrades.choosing).toBeNull();
		leave();
		upgrades.enter();
		expect(upgrades.choosing?.ids).toEqual([3]);
	});

	it('asks again about an offer that changed', async () => {
		has(1, toChoose(1));
		await upgrades.load();
		const leave = upgrades.enter();
		upgrades.decideLater();
		leave();
		has(2, toChoose(1, { revision: 'b' }));
		await upgrades.load();
		upgrades.enter();
		expect(shown()).toBe(1);
	});

	it('takes no answer for an offer that is gone or another one now', async () => {
		has(1, toChoose(1), toChoose(2), toChoose(3));
		await upgrades.load();
		upgrades.enter();
		has(2, toChoose(1, { revision: 'b' }), toChoose(3));
		await upgrades.load();
		expect(upgrades.choice).toMatchObject({ state: 'changed', upgrade: { revision: 'a' } });
		await upgrades.keepMine();
		await upgrades.useTheirs();
		expect(ipc.dismissUpgrades).not.toHaveBeenCalled();
		expect(ipc.applyUpgrades).not.toHaveBeenCalled();
		upgrades.showChangedChoice();
		expect(upgrades.choice).toMatchObject({ state: 'current', upgrade: { revision: 'b' } });

		has(3, upgrade(1), toChoose(3)); // It isn't one to choose any more.
		await upgrades.load();
		expect(upgrades.choice?.state).toBe('gone');
		upgrades.nextChoice(); // The second one is gone too.
		expect(shown()).toBe(3);
		expect(upgrades.choosing?.at).toBe(2);
		expect(ipc.decideUpgradesLater).not.toHaveBeenCalled();
	});

	it('stays at a song that failed', async () => {
		has(1, toChoose(1), toChoose(2));
		await upgrades.load();
		upgrades.enter();
		ipc.applyUpgrades.mockResolvedValue({ applied: 0, failures: [{ title: 'A', error: 'x' }] });
		await upgrades.useTheirs();
		expect(shown()).toBe(1);
		ipc.dismissUpgrades.mockRejectedValue(new Error('x'));
		await upgrades.keepMine();
		expect(shown()).toBe(1);
	});

	it('is not closed while a file is being swapped', async () => {
		has(1, toChoose(1), toChoose(2));
		await upgrades.load();
		upgrades.enter();
		let finish = (_: unknown) => {};
		ipc.applyUpgrades.mockReturnValue(new Promise((resolve) => (finish = resolve)));
		const swap = upgrades.useTheirs();
		upgrades.stopChoosing();
		upgrades.decideLater();
		expect(shown()).toBe(1);
		expect(ipc.decideUpgradesLater).not.toHaveBeenCalled();
		finish({ applied: 1, failures: [] });
		await swap;
		expect(shown()).toBe(2);
	});

	it('keeps them out of everything that takes several at once', async () => {
		has(1, upgrade(1), toChoose(2, { certainty: 'confirmed' }));
		await upgrades.load();
		upgrades.toggle(1, true);
		upgrades.toggle(2, true);
		expect(upgrades.chosen.map(({ id }) => id)).toEqual([1]);
		expect(upgrades.confirmed.map(({ id }) => id)).toEqual([1]);
	});
});

describe('what the user reads', () => {
	it('warns only about what applies', () => {
		expect(upgradeWarnings([upgrade(1)])).toEqual([]);
		expect(upgradeWarnings([upgrade(1, { icloud: 'replaced' })])[0]).toContain('play count');
		expect(upgradeWarnings([upgrade(1, { icloud: 'replaced' })])[0]).toContain('rating');
		expect(upgradeWarnings([upgrade(1, { icloud: 'replaced' })])[0]).toContain('other computers');
		expect(upgradeWarnings([upgrade(1, { icloud: 'replaced' })])[0]).toContain('isn’t certain');
		expect(upgradeWarnings([upgrade(1, { icloud: 'format' })])[0]).toContain('stays there');
		expect(upgradeWarnings([upgrade(1, { icloud: 'unknown' })])).toHaveLength(1);
		expect(upgradeWarnings([upgrade(1, { inMusicApp: true })])[0]).toContain('Music app');
		// The format is one drawback, and it has its own warning.
		expect(upgradeWarnings([upgrade(1, { canTag: false, drawbacks: ['WAV'] })])).toHaveLength(1);
		const wav = { path: 'a.wav', format: 'WAV', lossless: true, kbps: 1411, seconds: 9 };
		expect(upgradeWarnings([upgrade(1, { theirs: wav })])[0]).toContain('ALAC');
		expect(
			upgradeWarnings([upgrade(1), upgrade(2, { certainty: 'tradeoff', drawbacks: ['shorter'] })])
		).toEqual(['1 song: The new file is worse in some way. See its drawbacks in the list.']);
	});

	it('describes files and the check', () => {
		const file = { path: '', format: 'MP3', lossless: false, kbps: 320, seconds: 185 };
		expect(describeFile(file)).toBe('MP3, 320 kbps, 3:05');
		expect(describeFile({ ...file, format: '', kbps: 0, seconds: 0 })).toBe('');
		expect(describeCheck(check(1, 1, { state: 'waiting', total: 20, files: 34 }))).toContain(
			'up to 34 files'
		);
	});
});
