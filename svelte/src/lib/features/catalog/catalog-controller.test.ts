import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CatalogAlbum, CatalogDownload, CatalogSource } from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';
import { CatalogController } from './catalog-controller.svelte';

const tab = (gid: string, fetchedAt: number | null, hasSongs: boolean | null = null) => ({
	gid,
	name: gid,
	fetchedAt,
	hasSongs
});
const source = (id: number, ...tabs: CatalogSource['tabs']): CatalogSource => ({
	id,
	title: `Sheet ${id}`,
	mainArtist: '',
	url: '',
	tabs
});
const album = (key: string) => ({ key, name: key }) as CatalogAlbum;
let revision = 0;
const list = (...downloads: CatalogDownload[]) => ({ revision: ++revision, downloads });
const download = (id: number, status: CatalogDownload['status'], more = {}) =>
	({
		id,
		status,
		revision: ++revision,
		sourceId: 1,
		songKey: `s${id}`,
		unmappedArtists: [],
		...more
	}) as unknown as CatalogDownload;

describe('CatalogController', () => {
	const ipc = {
		getCatalogSources: vi.fn(),
		addCatalogSource: vi.fn(),
		removeCatalogSource: vi.fn(),
		refreshCatalogTab: vi.fn(),
		getCatalogTab: vi.fn(),
		getCatalogSongs: vi.fn(),
		chooseCatalogAlbum: vi.fn(),
		startCatalogDownloads: vi.fn(),
		getCatalogDownloads: vi.fn(),
		resolveCatalogArtists: vi.fn()
	};
	const onLibraryChange = vi.fn();
	let catalog: CatalogController;

	beforeEach(() => {
		vi.resetAllMocks();
		ipc.getCatalogSources.mockResolvedValue([
			source(1, tab('art', 5, false), tab('songs', 5, true))
		]);
		ipc.getCatalogTab.mockResolvedValue({ albums: [album('a'), album('b')] });
		ipc.getCatalogSongs.mockResolvedValue({ songs: [], total: 120, downloadableTotal: 0 });
		ipc.getCatalogDownloads.mockResolvedValue({ revision: 0, downloads: [] });
		catalog = new CatalogController({
			ipcActions: ipc as unknown as IpcActions,
			onLibraryChange
		});
	});

	afterEach(() => vi.useRealTimers());

	it('opens the first tab with songs without fetching it again', async () => {
		await catalog.open();
		expect([catalog.sourceId, catalog.gid]).toEqual([1, 'songs']);
		expect(ipc.refreshCatalogTab).not.toHaveBeenCalled();
		expect(catalog.view?.albums).toHaveLength(2);
	});

	it('fetches a tab the first time it is opened', async () => {
		ipc.getCatalogSources.mockResolvedValue([source(1, tab('new', null))]);
		ipc.refreshCatalogTab.mockResolvedValue({ source: null, problem: null });
		await catalog.open();
		expect(ipc.refreshCatalogTab).toHaveBeenCalledWith(1, 'new');
	});

	it('keeps showing the old copy when a refresh fails', async () => {
		await catalog.open();
		const problem = { kind: 'offline', message: 'No internet' };
		ipc.refreshCatalogTab.mockResolvedValue({ source: null, problem });
		await catalog.refresh();
		expect(catalog.problem).toEqual(problem);
		expect(catalog.view?.albums).toHaveLength(2);
		expect(catalog.refreshing).toBe(false);
	});

	it('ignores a refresh of a tab that is no longer shown', async () => {
		await catalog.open();
		let finish!: (value: unknown) => void;
		ipc.refreshCatalogTab.mockReturnValue(new Promise((resolve) => (finish = resolve)));
		const refresh = catalog.refresh();
		await catalog.selectTab('art');
		finish({ source: null, problem: { kind: 'other', message: 'x' } });
		await refresh;
		expect(catalog.problem).toBeNull();
		expect(catalog.refreshing).toBe(false);
	});

	it('shows the page of the latest request', async () => {
		await catalog.open();
		const resolvers: ((value: unknown) => void)[] = [];
		ipc.getCatalogSongs.mockImplementation(() => new Promise((resolve) => resolvers.push(resolve)));
		const first = catalog.selectAlbum('a');
		const second = catalog.selectAlbum('b');
		resolvers[1]({ songs: [], total: 2, downloadableTotal: 0 });
		resolvers[0]({ songs: [], total: 1, downloadableTotal: 0 });
		await Promise.all([first, second]);
		expect(catalog.page?.total).toBe(2);
	});

	it('goes back to the last page that exists', async () => {
		await catalog.open();
		await catalog.showPage(9);
		expect(catalog.pageIndex).toBe(2);
		expect(ipc.getCatalogSongs).toHaveBeenLastCalledWith(expect.anything(), 50, 100);
	});

	it('asks for each new album once, then downloads', async () => {
		await catalog.open();
		ipc.startCatalogDownloads
			.mockResolvedValueOnce({ started: 0, unmappedAlbums: [album('a'), album('b')] })
			.mockResolvedValueOnce({ started: 0, unmappedAlbums: [album('b')] })
			.mockResolvedValueOnce({ started: 3, unmappedAlbums: [] });
		const started = catalog.download(['s1', 's2', 's3']);

		await vi.waitFor(() => expect(catalog.albumQuestion?.album.key).toBe('a'));
		expect(catalog.albumQuestion?.remaining).toBe(2);
		await catalog.chooseAlbum(null);
		expect(ipc.chooseCatalogAlbum).toHaveBeenLastCalledWith(1, 'songs', 'a', null);

		await vi.waitFor(() => expect(catalog.albumQuestion?.album.key).toBe('b'));
		await catalog.chooseAlbum(7);
		expect(ipc.chooseCatalogAlbum).toHaveBeenLastCalledWith(1, 'songs', 'b', 7);
		expect(onLibraryChange).not.toHaveBeenCalled();

		expect(await started).toBe(3);
		expect(catalog.albumQuestion).toBeNull();
	});

	it('downloads nothing when the album question is cancelled', async () => {
		await catalog.open();
		ipc.startCatalogDownloads.mockResolvedValue({ started: 0, unmappedAlbums: [album('a')] });
		const started = catalog.download(['s1']);
		await vi.waitFor(() => expect(catalog.albumQuestion).not.toBeNull());
		catalog.albumQuestion?.settle(false);
		expect(await started).toBe(0);
		expect(ipc.startCatalogDownloads).toHaveBeenCalledTimes(1);
		expect(ipc.chooseCatalogAlbum).not.toHaveBeenCalled();
	});

	it('keeps the question open when the choice could not be saved', async () => {
		await catalog.open();
		void catalog.changeAlbum(album('a'));
		ipc.chooseCatalogAlbum.mockRejectedValue(new Error('album not found'));
		await expect(catalog.chooseAlbum(9)).rejects.toThrow();
		expect(catalog.albumQuestion?.album.key).toBe('a');
	});

	it('never takes an empty selection for "all songs"', async () => {
		await catalog.open();
		expect(await catalog.download([])).toBe(0);
		expect(ipc.startCatalogDownloads).not.toHaveBeenCalled();
	});

	it('reloads the library once for songs that finish together', async () => {
		await catalog.open();
		vi.useFakeTimers();
		catalog.updateDownloads([download(1, 'downloading'), download(2, 'downloading')]);
		catalog.updateDownloads([download(1, 'done')]);
		catalog.updateDownloads([download(2, 'done')]);
		await vi.advanceTimersByTimeAsync(1000);
		expect(onLibraryChange).toHaveBeenCalledTimes(1);
		catalog.updateDownloads([download(2, 'done')]);
		await vi.advanceTimersByTimeAsync(1000);
		expect(onLibraryChange).toHaveBeenCalledTimes(1);
		expect(catalog.downloads.map((d) => d.status)).toEqual(['done', 'done']);
	});

	it('asks for unknown artists, and asks again for those that come up later', async () => {
		catalog.updateDownloads([download(1, 'needsArtists', { unmappedArtists: ['A', 'B'] })]);
		expect(catalog.artistQuestion).toEqual(['A', 'B']);
		const later = download(2, 'needsArtists', { unmappedArtists: ['C'] });
		catalog.updateDownloads([later]);
		expect(catalog.artistQuestion).toEqual(['A', 'B']);

		ipc.getCatalogDownloads.mockResolvedValue(list(download(1, 'importing'), later));
		await catalog.resolveArtists({ A: 'CREATE_NEW', B: 3 });
		expect(ipc.resolveCatalogArtists).toHaveBeenCalledWith({ A: 'CREATE_NEW', B: 3 });
		expect(catalog.artistQuestion).toEqual(['C']);

		catalog.updateDownloads([download(2, 'cancelled')]);
		expect(catalog.artistQuestion).toBeNull();
	});

	it('reloads the library when a list says that a download is done', async () => {
		await catalog.open();
		vi.useFakeTimers();
		catalog.updateDownloads([download(1, 'importing')]);
		const done = download(1, 'done');
		ipc.getCatalogDownloads.mockResolvedValue(list(done));
		await catalog.loadDownloads();
		catalog.updateDownloads([done]); // the event comes last
		await vi.advanceTimersByTimeAsync(1000);
		expect(onLibraryChange).toHaveBeenCalledTimes(1);
	});

	it('ignores a list or an event that is older than what it shows', async () => {
		const importing = download(1, 'importing');
		const before = list(importing);
		const started = download(2, 'queued'); // after the list was made
		catalog.updateDownloads([download(1, 'done'), started]);
		ipc.getCatalogDownloads.mockResolvedValue(before);
		await catalog.loadDownloads();
		expect(catalog.downloads.map((d) => d.status)).toEqual(['done', 'queued']);

		ipc.getCatalogDownloads.mockResolvedValue(list()); // all cleared
		await catalog.loadDownloads();
		catalog.updateDownloads([importing]);
		ipc.getCatalogDownloads.mockResolvedValue(before);
		await catalog.loadDownloads();
		expect(catalog.downloads).toEqual([]);
	});

	it('lets the user come back to the question about artists', () => {
		catalog.updateDownloads([download(1, 'needsArtists', { unmappedArtists: ['A'] })]);
		catalog.postponeArtists();
		expect(catalog.artistQuestion).toBeNull();
		catalog.updateDownloads([download(2, 'needsArtists', { unmappedArtists: ['B'] })]);
		expect(catalog.artistQuestion).toBeNull();
		expect(catalog.isWaitingForArtists).toBe(true);
		expect(ipc.resolveCatalogArtists).not.toHaveBeenCalled();

		catalog.askForArtists();
		expect(catalog.artistQuestion).toEqual(['A', 'B']);

		// Once nothing waits, the next download asks by itself again.
		catalog.postponeArtists();
		catalog.updateDownloads([download(1, 'cancelled'), download(2, 'cancelled')]);
		catalog.updateDownloads([download(3, 'needsArtists', { unmappedArtists: ['C'] })]);
		expect(catalog.artistQuestion).toEqual(['C']);
	});
});
