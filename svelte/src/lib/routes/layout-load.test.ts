import { beforeEach, describe, expect, it, vi } from 'vitest';
import { prerender, ssr, trailingSlash } from '../../routes/+layout';
import { load } from '../../routes/[tab]/+layout';

vi.mock('$lib/ipc', () => ({
	getRawIpcBindings: vi.fn()
}));

import { getRawIpcBindings } from '$lib/ipc';

describe('+layout load', () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	it('loads initial IPC data without mutating app stores', async () => {
		vi.mocked(getRawIpcBindings).mockReturnValue({
			GetInitialData: vi.fn().mockResolvedValue({
				songs: [],
				songsCount: 0,
				albums: [],
				artists: [],
				producers: [],
				settings: {
					id: 1,
					clearTrackNumberOnUpload: false,
					importToAppleMusic: true,
					appleMusicMethod: 'applescript',
					automaticallyMakeSingles: false,
					updatedAt: 1
				},
				isMac: true,
				songsPerPage: 25,
				hasUnsyncedChanges: true
			})
		} as never);

		const result = await load();

		expect(ssr).toBe(false);
		expect(prerender).toBe(false);
		expect(trailingSlash).toBe('always');
		expect(result.songs).toEqual([]);
		expect(result.hasUnsyncedChanges).toBe(true);
		expect(result.songsPerPage).toBe(25);
	});

	it('passes the cause of a failure to the error page', async () => {
		vi.mocked(getRawIpcBindings).mockReturnValue({
			GetInitialData: vi.fn().mockRejectedValue(new Error('disk I/O error'))
		} as never);

		await expect(load()).rejects.toMatchObject({
			status: 500,
			body: { message: 'disk I/O error' }
		});
	});
});
