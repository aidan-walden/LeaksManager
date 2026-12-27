import type { UpgradeCandidate, UpgradeCandidates, UpgradeCheck } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';

// The selection outlives the app, so that a check that was interrupted can go on with the
// songs that the user chose. Go stores what it compared, and those songs drop out.
const STORAGE_KEY = 'upgrade-selection';
const REFRESH_DELAY = 500;

function restoreSelection(): ReadonlySet<number> {
	try {
		const ids: unknown = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]');
		return new Set(Array.isArray(ids) ? ids.filter(Number.isInteger) : []);
	} catch {
		return new Set();
	}
}

const canCompare = ({ state }: UpgradeCandidate) => state !== 'done';

// Lets the user choose which songs to compare with the files in the sheets, before anything
// is downloaded.
export class UpgradePicker {
	isOpen = $state(false);
	list = $state.raw<UpgradeCandidates | null>(null);
	hasFailed = $state(false);
	search = $state('');
	hideDone = $state(true);
	// The songs' IDs. A new set each time, because it can have thousands.
	selected = $state.raw(restoreSelection());
	#isStarting = $state(false);

	doneCount = $derived(this.list?.songs.filter((song) => !canCompare(song)).length ?? 0);
	#found = $derived.by(() => {
		const words = this.search.toLowerCase().split(/\s+/).filter(Boolean);
		return (this.list?.songs ?? []).filter((song) => {
			const text = [song.title, song.artist, song.album, song.sheetTitle].join(' ').toLowerCase();
			return words.every((word) => text.includes(word));
		});
	});
	shown = $derived(this.hideDone ? this.#found.filter(canCompare) : this.#found);
	// Whether the search only finds songs that are hidden.
	hidesAll = $derived(this.shown.length === 0 && this.#found.length > 0);
	selectable = $derived(this.shown.filter(canCompare));
	selectedShown = $derived(this.selectable.filter(({ songId }) => this.selected.has(songId)));
	// Also those that the search hides.
	chosen = $derived(
		this.list?.songs.filter((song) => canCompare(song) && this.selected.has(song.songId)) ?? []
	);
	files = $derived(this.chosen.reduce((sum, song) => sum + song.files, 0));
	canStart = $derived(this.chosen.length > 0 && !this.#isStarting);

	#ipcActions: IpcActions;
	#latestRequest = 0;
	#refreshTimer: ReturnType<typeof setTimeout> | undefined;

	constructor(ipcActions: IpcActions) {
		this.#ipcActions = ipcActions;
	}

	open() {
		this.isOpen = true;
		return this.load();
	}

	close = () => {
		this.isOpen = false;
	};

	async load() {
		const request = ++this.#latestRequest;
		try {
			const list = await this.#ipcActions.getUpgradeCandidates();
			if (request !== this.#latestRequest) return;
			this.list = list;
			this.hasFailed = false;
			// What was deleted, compared or taken off the sheet must not come back selected later.
			const open = new Set(
				list.songs.filter(canCompare).map(({ songId }: UpgradeCandidate) => songId)
			);
			this.#select([...this.selected].filter((id) => open.has(id)));
		} catch {
			// The IPC layer has already shown the error.
			if (request === this.#latestRequest) this.hasFailed = true;
		}
	}

	// For changes to the library, the sheets or the results, which often come in a row.
	refreshSoon() {
		if (!this.isOpen) return;
		this.#refreshTimer ??= setTimeout(() => {
			this.#refreshTimer = undefined;
			if (this.isOpen) void this.load();
		}, REFRESH_DELAY);
	}

	// What the check didn't get to stays selected, to go on with it later.
	async afterCheck(check: UpgradeCheck) {
		if (!this.isOpen && check.chosen === 0) return;
		await this.load();
		if (check.chosen === 0 || !check.finished) return;
		// These were just tried.
		const broken = new Set(
			this.chosen.filter(({ state }) => state === 'broken').map(({ songId }) => songId)
		);
		this.#select([...this.selected].filter((id) => !broken.has(id)));
	}

	toggle(songId: number, on: boolean) {
		this.#toggle([songId], on);
	}

	// All that the search shows, also those that aren't rendered yet.
	toggleShown(on: boolean) {
		this.#toggle(
			this.selectable.map(({ songId }) => songId),
			on
		);
	}

	clear = () => this.#select([]);

	start = async () => {
		if (!this.canStart) return;
		this.#isStarting = true;
		try {
			await this.#ipcActions.startUpgradeCheckOf({
				songIds: this.chosen.map(({ songId }) => songId),
				files: this.files
			});
		} catch {
			// The IPC layer has already shown the error.
		} finally {
			this.#isStarting = false;
		}
	};

	#toggle(ids: number[], on: boolean) {
		const selected = new Set(this.selected);
		for (const id of ids) {
			if (on) selected.add(id);
			else selected.delete(id);
		}
		this.#select(selected);
	}

	#select(ids: Iterable<number>) {
		this.selected = new Set(ids);
		try {
			localStorage.setItem(STORAGE_KEY, JSON.stringify([...this.selected]));
		} catch {
			// Then it only lasts until the app closes.
		}
	}
}
