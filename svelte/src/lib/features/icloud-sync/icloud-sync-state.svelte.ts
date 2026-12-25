import type { ICloudSyncStatus } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';

// A first sync adds songs all the time, so the views only follow every now and then.
const REFRESH_DELAY = 2000;

type ICloudSyncOptions = {
	ipcActions: Pick<IpcActions, 'getICloudSync' | 'setICloudSync'>;
	// Called when the sync changed the library.
	onLibraryChange: () => Promise<void> | void;
	// Whether the user is in the middle of something that a refresh could close.
	isEditing: () => boolean;
	// Called once when the user has to sign in again.
	onExpired: (message: string) => void;
};

// Whether a form or menu is open, which a refresh of the views would close.
export const isEditing = () =>
	document.querySelector('[role=dialog], [role=alertdialog], [role=menu]') !== null;

// What the sync from the iCloud Music Library is doing. It runs in Go, whatever is on screen.
export class ICloudSyncState {
	status = $state.raw<ICloudSyncStatus | null>(null);
	busy = $state(false);

	private libraryChanges = 0;
	private saidExpired = false;
	private refresh: ReturnType<typeof setTimeout> | undefined;

	constructor(private options: ICloudSyncOptions) {}

	async load() {
		this.update(await this.options.ipcActions.getICloudSync());
	}

	async setEnabled(enabled: boolean) {
		if (this.busy) return;
		this.busy = true;
		try {
			this.update(await this.options.ipcActions.setICloudSync(enabled));
		} finally {
			this.busy = false;
		}
	}

	update(status: ICloudSyncStatus) {
		// An event can overtake the answer to a call.
		if (this.status && status.revision < this.status.revision) return;
		this.status = status;

		if (status.state === 'expired' && !this.saidExpired) {
			this.saidExpired = true;
			this.options.onExpired(status.error ?? 'Sign in to Apple Music again.');
		} else if (status.state === 'idle' || status.state === 'off') {
			this.saidExpired = false;
		}

		if (status.libraryChanges > this.libraryChanges) {
			this.libraryChanges = status.libraryChanges;
			this.requestRefresh();
		}
	}

	// Refreshes the views soon, but not while the user is editing.
	requestRefresh() {
		this.refresh ??= setTimeout(this.refreshLibrary, REFRESH_DELAY);
	}

	private refreshLibrary = () => {
		if (this.options.isEditing()) {
			this.refresh = setTimeout(this.refreshLibrary, REFRESH_DELAY);
			return;
		}
		this.refresh = undefined;
		void this.options.onLibraryChange();
	};
}

// Says how the sync is going, or returns '' if there is nothing to say.
export function describeSync(status: ICloudSyncStatus | null, methodIsSaved: boolean): string {
	if (!status) return '';
	if (!status.signedIn) return 'Sign in to your Apple account first.';
	if (!status.enabled) return '';
	if (!methodIsSaved) return 'Starts once you save the import method.';
	switch (status.state) {
		case 'loading':
			return `Getting songs: ${status.done} of ${status.total}`;
		case 'failed':
			return `${sentence(status.error ?? 'The sync failed')} The sync tries again by itself.`;
		case 'expired':
			return sentence(status.error ?? 'Sign in again');
		case 'idle':
			return status.syncedAt ? `Up to date. Last synced ${formatTime(status.syncedAt)}.` : '';
		default:
			return 'Checking for changes…';
	}
}

// Go's messages start in lower case and have no full stop.
function sentence(message: string) {
	return `${message[0].toUpperCase()}${message.slice(1).replace(/\.$/, '')}.`;
}

function formatTime(seconds: number) {
	const time = new Date(seconds * 1000);
	const isToday = time.toDateString() === new Date().toDateString();
	return time.toLocaleString(undefined, {
		dateStyle: isToday ? undefined : 'medium',
		timeStyle: 'short'
	});
}
