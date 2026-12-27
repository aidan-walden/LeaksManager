import type { SongReadable } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';

// All songs of the library, for the views that look for an album's or a person's songs. The
// initial data only has the first page, so they are loaded once such a view opens.
export class LibrarySongs {
	// Null until they are loaded for the first time. Old songs stay while new ones load.
	all = $state.raw<SongReadable[] | null>(null);
	failed = $state(false);

	private loadedFor: unknown = null;

	constructor(private ipcActions: Pick<IpcActions, 'getSongsReadable'>) {}

	// Loads the songs, unless they were already loaded for this version of the library. The first
	// page of songs is a new array after every change, so it serves as the version.
	async load(version: unknown, count: number) {
		if (this.loadedFor === version) return;
		this.loadedFor = version;
		this.failed = false;
		try {
			const songs = await this.ipcActions.getSongsReadable(count, 0);
			if (this.loadedFor === version) this.all = songs;
		} catch {
			// The failed call already showed a toast.
			if (this.loadedFor !== version) return;
			this.loadedFor = null;
			this.failed = true;
		}
	}
}
