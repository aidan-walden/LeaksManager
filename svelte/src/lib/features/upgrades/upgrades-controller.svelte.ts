import { SvelteSet } from 'svelte/reactivity';
import { toast } from 'svelte-sonner';
import { plural } from '$lib/features/catalog/format';
import type { Upgrade, UpgradeCheck, UpgradeList } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';

// A check finds offers all the time, so the list only follows every now and then.
const RELOAD_DELAY = 500;

type UpgradesOptions = {
	ipcActions: IpcActions;
	// Called when songs have other files than before.
	onLibraryChange: () => Promise<void> | void;
};

// An upgrade needs a file. Without one the user has to get it in the browser first.
export const canApply = (upgrade: Upgrade) => upgrade.theirs.path !== null;

// Go refuses an offer that has changed since the user saw it.
const asSeen = ({ id, revision }: Upgrade) => ({ id, revision });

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
		this.list?.upgrades.filter(({ certainty }) => certainty === 'confirmed') ?? []
	);
	chosen = $derived(this.list?.upgrades.filter(({ id }) => this.selected.has(id)) ?? []);
	// What the user can still do here after removing the last sheet.
	hasLeftovers = $derived(
		this.list !== null &&
			(this.list.upgrades.length > 0 ||
				this.list.replaced.songs.length > 0 ||
				this.list.replaced.files > 0)
	);
	isChecking = $derived(this.check !== null && this.check.state !== 'idle');

	#ipcActions: IpcActions;
	#onLibraryChange: UpgradesOptions['onLibraryChange'];
	#reloadTimer: ReturnType<typeof setTimeout> | undefined;

	constructor(options: UpgradesOptions) {
		this.#ipcActions = options.ipcActions;
		this.#onLibraryChange = options.onLibraryChange;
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
	}

	// Takes in what Go reports. An event can overtake the answer to a call.
	updateCheck(check: UpgradeCheck) {
		if (this.check && check.revision < this.check.revision) return;
		this.check = check;
		if (check.changes > (this.list?.check.changes ?? 0)) {
			this.#reloadTimer ??= setTimeout(() => {
				this.#reloadTimer = undefined;
				void this.load();
			}, RELOAD_DELAY);
		}
	}

	start = () => this.#ipcActions.startUpgradeCheck();
	continue = () => this.#ipcActions.continueUpgradeCheck();
	cancel = () => this.#ipcActions.cancelUpgradeCheck();

	toggle(id: number, on: boolean) {
		if (on) this.selected.add(id);
		else this.selected.delete(id);
	}

	apply(upgrades: Upgrade[]) {
		return this.#change(async () => {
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
		}, true);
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
