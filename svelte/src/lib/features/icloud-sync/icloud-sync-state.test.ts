import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ICloudSyncStatus } from '$lib/ipc';
import { describeSync, ICloudSyncState } from './icloud-sync-state.svelte';

const status = (changes: Partial<ICloudSyncStatus> = {}): ICloudSyncStatus => ({
	signedIn: true,
	enabled: true,
	state: 'idle',
	done: 0,
	total: 0,
	waiting: 0,
	error: null,
	syncedAt: null,
	libraryChanges: 0,
	revision: 1,
	...changes
});

function setup() {
	const options = {
		ipcActions: { getICloudSync: vi.fn(), setICloudSync: vi.fn() },
		onLibraryChange: vi.fn(),
		isEditing: vi.fn(() => false),
		onExpired: vi.fn()
	};
	return { ...options, sync: new ICloudSyncState(options) };
}

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

describe('ICloudSyncState', () => {
	it('ignores an answer that an event overtook', async () => {
		const { sync, ipcActions } = setup();
		ipcActions.setICloudSync.mockImplementation(async () => {
			sync.update(status({ state: 'loading', revision: 5 }));
			return status({ state: 'off', revision: 4 });
		});
		await sync.setEnabled(true);
		expect(sync.status?.state).toBe('loading');
		expect(sync.busy).toBe(false);
	});

	it('stays as it was when turning it on fails', async () => {
		const { sync, ipcActions } = setup();
		sync.update(status({ enabled: false, state: 'off' }));
		ipcActions.setICloudSync.mockRejectedValue(new Error('no'));
		await expect(sync.setEnabled(true)).rejects.toThrow('no');
		expect(sync.status?.enabled).toBe(false);
		expect(sync.busy).toBe(false);
	});

	it('refreshes the views now and then while songs keep coming', () => {
		const { sync, onLibraryChange } = setup();
		for (let n = 1; n <= 50; n++) {
			sync.update(status({ libraryChanges: n, revision: n }));
			vi.advanceTimersByTime(100);
		}
		expect(onLibraryChange).toHaveBeenCalledTimes(2);
		vi.advanceTimersByTime(5000);
		expect(onLibraryChange).toHaveBeenCalledTimes(3);
		sync.update(status({ libraryChanges: 50, revision: 51 }));
		vi.advanceTimersByTime(5000);
		expect(onLibraryChange).toHaveBeenCalledTimes(3);
	});

	it('does not refresh under an open dialog', () => {
		const { sync, onLibraryChange, isEditing } = setup();
		isEditing.mockReturnValue(true);
		sync.update(status({ libraryChanges: 1 }));
		vi.advanceTimersByTime(60_000);
		expect(onLibraryChange).not.toHaveBeenCalled();
		isEditing.mockReturnValue(false);
		vi.advanceTimersByTime(2000);
		expect(onLibraryChange).toHaveBeenCalledTimes(1);
	});

	it('says once that the sign-in expired', () => {
		const { sync, onExpired } = setup();
		const expired = { state: 'expired', error: 'sign in again' } as const;
		sync.update(status({ ...expired, revision: 1 }));
		sync.update(status({ state: 'checking', revision: 2 }));
		sync.update(status({ ...expired, revision: 3 }));
		expect(onExpired).toHaveBeenCalledTimes(1);
		sync.update(status({ revision: 4 }));
		sync.update(status({ ...expired, revision: 5 }));
		expect(onExpired).toHaveBeenCalledTimes(2);
	});
});

describe('describeSync', () => {
	it.each([
		[status({ signedIn: false, enabled: false }), 'Sign in to your Apple account first.'],
		[status({ enabled: false, state: 'off' }), ''],
		[status({ state: 'off' }), 'Checking for changes…'],
		[status({ state: 'loading', done: 12, total: 340 }), 'Getting songs: 12 of 340'],
		[status({ state: 'failed', error: 'no luck' }), 'No luck. The sync tries again by itself.'],
		[status({ state: 'expired', error: 'sign in again.' }), 'Sign in again.']
	])('%o', (given, expected) => expect(describeSync(given, true)).toBe(expected));

	it('explains why nothing happens before the method is saved', () => {
		expect(describeSync(status({ state: 'off' }), false)).toContain('save');
	});
});
