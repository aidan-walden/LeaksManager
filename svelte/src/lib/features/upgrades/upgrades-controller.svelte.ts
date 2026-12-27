import { SvelteSet } from 'svelte/reactivity';
import { toast } from 'svelte-sonner';
import { plural } from '$lib/features/catalog/format';
import type { Upgrade, UpgradeCheck, UpgradeList } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';
import { UpgradePicker } from './upgrade-picker.svelte';

// A check finds offers all the time, so the list only follows every now and then.
const RELOAD_DELAY = 500;
// How long to wait before looking again whether another dialog is still open.
const ASK_AGAIN_DELAY = 500;

type UpgradesOptions = {
	ipcActions: IpcActions;
	// Called when songs have other files than before.
	onLibraryChange: () => Promise<void> | void;
	// Whether another dialog or a menu is open, which a question must not cover.
	isDialogOpen: () => boolean;
};

// An upgrade needs a file. Without one the user has to get it in the browser first.
export const canApply = (upgrade: Upgrade) => upgrade.theirs.path !== null;

// Go refuses an offer that has changed since the user saw it.
const asSeen = ({ id, revision }: Upgrade) => ({ id, revision });
const asKey = ({ id, revision }: Upgrade) => `${id} ${revision}`;

// The songs whose files the user has to choose between, one after the other.
type Choosing = {
	ids: number[];
	at: number;
	// What the dialog shows. The list can change in the meantime.
	shown: Upgrade;
};

// Holds the better versions that the sheets have for the user's songs. The check for them
// runs in Go, whatever is on screen.
export class UpgradesController {
	isOpen = $state(false);
	list = $state.raw<UpgradeList | null>(null);
	check = $state.raw<UpgradeCheck | null>(null);
	selected = new SvelteSet<number>();
	// What is being changed right now, so that nothing starts twice.
	busy = $state(false);

	confirmed = $derived(
		this.list?.upgrades.filter(
			({ certainty, decision }) => certainty === 'confirmed' && !decision
		) ?? []
	);
	chosen = $derived(
		this.list?.upgrades.filter(({ id, decision }) => this.selected.has(id) && !decision) ?? []
	);
	// Each file is better in some way, so these are only taken one by one, in their own dialog.
	decisions = $derived(this.list?.upgrades.filter(({ decision }) => decision) ?? []);
	choosing = $state.raw<Choosing | null>(null);
	// What the user can still do here after removing the last sheet.
	hasLeftovers = $derived(
		this.list !== null &&
			(this.list.upgrades.length > 0 ||
				this.list.replaced.songs.length > 0 ||
				this.list.replaced.files > 0)
	);
	// Chooses the songs for a check.
	picker: UpgradePicker;
	isChecking = $derived(this.check !== null && this.check.state !== 'idle');

	// The offer in the dialog, as it is now, or as the user saw it if it is another one now.
	choice = $derived.by(() => {
		if (!this.choosing) return null;
		const { shown } = this.choosing;
		const now = this.decisions.find(({ id }) => id === shown.id);
		if (!now) return { upgrade: shown, state: 'gone' as const };
		if (now.revision !== shown.revision) return { upgrade: shown, state: 'changed' as const };
		return { upgrade: now, state: 'current' as const };
	});

	#ipcActions: IpcActions;
	#isDialogOpen: UpgradesOptions['isDialogOpen'];
	#isVisible = false;
	// Whether to ask about the offers that the user hasn't seen, as soon as that is possible.
	#wantsToAsk = false;
	#askTimer: ReturnType<typeof setTimeout> | undefined;
	// Left for later just now, which the list may not know yet.
	#asked = new Set<string>();
	#onLibraryChange: UpgradesOptions['onLibraryChange'];
	#reloadTimer: ReturnType<typeof setTimeout> | undefined;

	constructor(options: UpgradesOptions) {
		this.#ipcActions = options.ipcActions;
		this.picker = new UpgradePicker(options.ipcActions);
		this.#onLibraryChange = options.onLibraryChange;
		this.#isDialogOpen = options.isDialogOpen;
	}

	async load() {
		const list = await this.#ipcActions.getUpgrades();
		// A slower answer can have an older list.
		if (this.list && list.check.changes < this.list.check.changes) return;
		// An offer that changed isn't the one that the user selected.
		const revisions = new Map(
			list.upgrades.map(({ id, revision }: Upgrade) => [id, revision] as const)
		);
		for (const { id, revision } of this.list?.upgrades ?? []) {
			if (revisions.get(id) !== revision) this.selected.delete(id);
		}
		this.list = list;
		this.updateCheck(list.check);
		if (!this.isChecking) this.picker.refreshSoon();
		this.#ask();
	}

	// Takes in what Go reports. An event can overtake the answer to a call.
	updateCheck(check: UpgradeCheck) {
		if (this.check && check.revision < this.check.revision) return;
		// A check that the user cancelled has neither finished nor a problem.
		const isDone = check.state === 'idle' && (check.finished || check.problems.length > 0);
		if (this.isChecking && isDone && this.#isVisible) this.#wantsToAsk = true;
		const isOver = this.isChecking && check.state === 'idle';
		// What the check finds takes the place of the list of songs to choose from.
		if (!this.isChecking && check.state !== 'idle') this.picker.close();
		this.check = check;
		if (isOver) void this.picker.afterCheck(check);
		if (check.changes > (this.list?.check.changes ?? 0)) {
			this.#reloadTimer ??= setTimeout(() => {
				this.#reloadTimer = undefined;
				void this.load();
			}, RELOAD_DELAY);
		}
		this.#ask();
	}

	// For the view with the offers: call it when the view opens, and the result when it closes.
	enter = () => {
		this.#isVisible = this.#wantsToAsk = true;
		this.#ask();
		return () => {
			this.#isVisible = this.#wantsToAsk = false;
			clearTimeout(this.#askTimer);
			this.#askTimer = undefined;
			this.choosing = null;
		};
	};

	// Asks by itself, once per offer. If this isn't the moment, a later call does it.
	#ask() {
		if (!this.#wantsToAsk || this.choosing || this.busy || this.isChecking) return;
		if (!this.list || this.list.check.changes < (this.check?.changes ?? 0)) return;
		const open = this.decisions.filter(
			(upgrade) => !upgrade.asked && !this.#asked.has(asKey(upgrade))
		);
		if (open.length > 0 && this.#isDialogOpen()) {
			this.#askTimer ??= setTimeout(() => {
				this.#askTimer = undefined;
				this.#ask();
			}, ASK_AGAIN_DELAY);
			return;
		}
		this.#wantsToAsk = false;
		this.choose(open);
	}

	// Lets the user choose between the files of each song.
	choose = (upgrades: Upgrade[]) => {
		if (upgrades.length === 0) return;
		this.choosing = { ids: upgrades.map(({ id }) => id), at: 0, shown: upgrades[0] };
	};

	// Goes on with the next song that still has something to choose.
	nextChoice = () => {
		if (!this.choosing) return;
		const { ids } = this.choosing;
		for (let at = this.choosing.at + 1; at < ids.length; at++) {
			const shown = this.decisions.find(({ id }) => id === ids[at]);
			if (shown) {
				this.choosing = { ids, at, shown };
				return;
			}
		}
		this.choosing = null;
	};

	showChangedChoice = () => {
		const now = this.decisions.find(({ id }) => id === this.choosing?.shown.id);
		if (this.choosing && now) this.choosing = { ...this.choosing, shown: now };
	};

	keepMine = () => {
		const choice = this.choice;
		if (choice?.state !== 'current') return;
		return this.#change(async () => {
			await this.#ipcActions.dismissUpgrades([asSeen(choice.upgrade)]);
			this.nextChoice();
		});
	};

	useTheirs = () => {
		const choice = this.choice;
		if (choice?.state !== 'current') return;
		return this.#change(async () => {
			if ((await this.#take([choice.upgrade])) > 0) this.nextChoice();
		}, true);
	};

	decideLater = () => {
		if (this.busy) return;
		this.#noteAsked();
		this.nextChoice();
	};

	// Closing leaves this one for later. The user wasn't asked about the ones after it.
	stopChoosing = () => {
		if (this.busy) return;
		this.#noteAsked();
		this.choosing = null;
	};

	#noteAsked() {
		if (this.choice?.state !== 'current' || this.choice.upgrade.asked) return;
		const { upgrade } = this.choice;
		this.#asked.add(asKey(upgrade));
		// The IPC layer shows an error. Then the app asks again after a restart.
		this.#ipcActions.decideUpgradesLater([asSeen(upgrade)]).catch(() => {});
	}

	start = () => this.#ipcActions.startUpgradeCheck();
	// Instead of all, after seeing how many that would be.
	chooseSongs = () => {
		if (this.isChecking) void this.cancel();
		void this.picker.open();
	};
	continue = () => this.#ipcActions.continueUpgradeCheck();
	cancel = () => this.#ipcActions.cancelUpgradeCheck();

	toggle(id: number, on: boolean) {
		if (on) this.selected.add(id);
		else this.selected.delete(id);
	}

	apply(upgrades: Upgrade[]) {
		return this.#change(async () => void (await this.#take(upgrades)), true);
	}

	async #take(upgrades: Upgrade[]) {
		const { applied, failures } = await this.#ipcActions.applyUpgrades(upgrades.map(asSeen));
		if (applied > 0) toast.success(`Upgraded ${plural(applied, 'song')}`);
		if (failures.length > 0) {
			toast.error(`${plural(failures.length, 'song')} couldn't be upgraded`, {
				description: failures
					.slice(0, 3)
					.map(({ title, error }) => `${title}: ${error}`)
					.join('\n')
			});
		}
		return applied;
	}

	dismiss(upgrade: Upgrade) {
		return this.#change(() => this.#ipcActions.dismissUpgrades([asSeen(upgrade)]));
	}

	useFile(upgrade: Upgrade, file: File) {
		return this.#change(() => this.#ipcActions.useFileForUpgrade(upgrade.id, file));
	}

	undo(songId: number) {
		return this.#change(async () => {
			const twoTracks = await this.#ipcActions.undoUpgrade(songId);
			toast.success('The song has its old file again');
			if (twoTracks) {
				toast.warning('Apple Music may have the song twice now', {
					description:
						'The better version was already on its way there. If you see both, delete the one that you don’t want in Apple Music.',
					duration: Infinity
				});
			}
		}, true);
	}

	deleteOldFiles() {
		return this.#change(() => this.#ipcActions.deleteReplacedFiles());
	}

	async #change(action: () => Promise<void>, changesLibrary = false) {
		if (this.busy) return;
		this.busy = true;
		try {
			await action();
		} catch {
			// The IPC layer has already shown the error.
		} finally {
			this.busy = false;
			await this.load();
			if (changesLibrary) await this.#onLibraryChange();
		}
	}
}
