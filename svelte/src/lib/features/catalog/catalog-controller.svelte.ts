import { SvelteSet } from 'svelte/reactivity';
import type {
	ArtistMapping,
	CatalogAlbum,
	CatalogDownload,
	CatalogDownloadList,
	CatalogProblem,
	CatalogQuery,
	CatalogSongPage,
	CatalogSource,
	CatalogTabView
} from '$lib/ipc';
import type { IpcActions } from '$lib/services/ipc-actions.svelte';

export const SONGS_PER_PAGE = 50;

const RELOAD_DELAY = 1000;
const SEARCH_DELAY = 200;

export type CatalogFilters = {
	search: string;
	downloadableOnly: boolean;
	hideInLibrary: boolean;
	type: string;
	availability: string;
	quality: string;
};

const noFilters: CatalogFilters = {
	search: '',
	downloadableOnly: false,
	hideInLibrary: false,
	type: '',
	availability: '',
	quality: ''
};

// The question where an album's songs should go. `settle` tells whether it was answered.
type AlbumQuestion = {
	album: CatalogAlbum;
	remaining: number;
	sourceId: number;
	gid: string;
	settle: (answered: boolean) => void;
};

type CatalogControllerOptions = {
	ipcActions: IpcActions;
	// Called when the library's songs, albums or artists changed.
	onLibraryChange: () => Promise<void> | void;
};

export function isActive({ status }: CatalogDownload) {
	return status !== 'done' && status !== 'failed' && status !== 'cancelled';
}

function isWaiting({ status }: CatalogDownload) {
	return status === 'needsArtists';
}

// Holds what the Catalog view shows, and its downloads. It outlives the view, so coming back
// shows the same place, and downloads can ask their questions from any view.
export class CatalogController {
	sources = $state.raw<CatalogSource[] | null>(null);
	sourceId = $state<number | null>(null);
	gid = $state('');
	albumKey = $state<string | null>(null);
	filters = $state<CatalogFilters>({ ...noFilters });
	pageIndex = $state(0);

	view = $state.raw<CatalogTabView | null>(null);
	page = $state.raw<CatalogSongPage | null>(null);
	selected = new SvelteSet<string>();

	refreshing = $state(false);
	problem = $state.raw<CatalogProblem | null>(null);

	downloads = $state.raw<CatalogDownload[]>([]);
	albumQuestion = $state.raw<AlbumQuestion | null>(null);
	// The open question about artists. It doesn't grow while the user answers.
	artistQuestion = $state.raw<string[] | null>(null);

	source = $derived(this.sources?.find((source) => source.id === this.sourceId) ?? null);
	tab = $derived(this.source?.tabs.find((tab) => tab.gid === this.gid) ?? null);
	album = $derived(this.view?.albums.find((album) => album.key === this.albumKey) ?? null);
	hasFilters = $derived(
		Object.entries(noFilters).some(([name, value]) => this.filters[name as 'search'] !== value)
	);

	isWaitingForArtists = $derived(this.downloads.some(isWaiting));

	#artistsPostponed = false;
	#listRevision = 0;
	#ipcActions: IpcActions;
	#onLibraryChange: CatalogControllerOptions['onLibraryChange'];
	#latestTabRequest = 0;
	#latestSongsRequest = 0;
	#latestRefresh = 0;
	#searchTimer: ReturnType<typeof setTimeout> | undefined;
	#reloadTimer: ReturnType<typeof setTimeout> | undefined;

	constructor(options: CatalogControllerOptions) {
		this.#ipcActions = options.ipcActions;
		this.#onLibraryChange = options.onLibraryChange;
	}

	// Loads the view, or brings it up to date with changes made in other views.
	async open() {
		await this.#loadSources();
		if (this.source) {
			await this.reload();
		} else if (this.sources?.length) {
			await this.selectSource(this.sources[0].id);
		}
	}

	async loadDownloads() {
		const { revision, downloads }: CatalogDownloadList =
			await this.#ipcActions.getCatalogDownloads();
		if (revision < this.#listRevision) return; // a newer list came first
		this.#listRevision = revision;
		const listed = new Map(downloads.map((download) => [download.id, download]));
		// An event can be newer than this list, both for a download in it and for one that
		// started after it. Anything else that it lacks was cleared.
		const newer = this.downloads.filter((download) => download.revision > revision);
		for (const download of newer) listed.set(download.id, download);
		this.#setDownloads([...listed.values()]);
	}

	// Takes in the downloads that Go reports as changed.
	updateDownloads(changed: CatalogDownload[]) {
		const downloads = new Map(this.downloads.map((download) => [download.id, download]));
		for (const download of changed) {
			const known = downloads.get(download.id)?.revision ?? this.#listRevision;
			if (download.revision > known) downloads.set(download.id, download);
		}
		this.#setDownloads([...downloads.values()]);
	}

	#setDownloads(downloads: CatalogDownload[]) {
		const wasDone = new Set(
			this.downloads.filter(({ status }) => status === 'done').map(({ id }) => id)
		);
		this.downloads = downloads;
		if (!this.isWaitingForArtists) {
			this.artistQuestion = null;
			this.#artistsPostponed = false;
		} else if (!this.#artistsPostponed) {
			this.askForArtists();
		}
		if (downloads.some(({ id, status }) => status === 'done' && !wasDone.has(id))) {
			this.#scheduleReload();
		}
	}

	async #loadSources() {
		this.sources = await this.#ipcActions.getCatalogSources();
	}

	// --- Sheets and tabs ---

	async selectSource(id: number, gid?: string) {
		const tabs = this.sources?.find((source) => source.id === id)?.tabs ?? [];
		const first = tabs.find((tab) => tab.hasSongs) ?? tabs[0];
		this.sourceId = id;
		await this.selectTab(gid ?? first?.gid ?? '');
	}

	async selectTab(gid: string) {
		this.gid = gid;
		this.albumKey = null;
		this.filters = { ...noFilters };
		this.pageIndex = 0;
		this.selected.clear();
		this.view = null;
		this.page = null;
		this.problem = null;
		this.refreshing = false;
		this.#latestRefresh++;
		if (this.tab && this.tab.fetchedAt === null) {
			await this.refresh();
		} else {
			await this.reload();
		}
	}

	async refresh() {
		if (this.sourceId === null) return;
		const refresh = ++this.#latestRefresh;
		this.refreshing = true;
		this.problem = null;
		try {
			const { problem } = await this.#ipcActions.refreshCatalogTab(this.sourceId, this.gid);
			await this.#loadSources();
			if (refresh !== this.#latestRefresh) return;
			this.problem = problem;
			await this.reload();
		} finally {
			if (refresh === this.#latestRefresh) this.refreshing = false;
		}
	}

	// Adds a sheet and shows it. Returns the problem if it couldn't be read.
	async addSource(url: string, mainArtist: string): Promise<CatalogProblem | null> {
		const { source, problem } = await this.#ipcActions.addCatalogSource(url, mainArtist);
		if (!source) return problem;
		await this.#loadSources();
		// The link's own tab is the one that was just fetched.
		const fetched = source.tabs
			.filter((tab) => tab.fetchedAt !== null)
			.sort((a, b) => b.fetchedAt! - a.fetchedAt!)[0];
		await this.selectSource(source.id, fetched?.gid);
		this.problem ??= problem;
		return null;
	}

	async setMainArtist(id: number, mainArtist: string) {
		await this.#ipcActions.setCatalogMainArtist(id, mainArtist);
		await this.#loadSources();
		await this.reload();
	}

	async removeSource(id: number) {
		await this.#ipcActions.removeCatalogSource(id);
		this.sourceId = null;
		this.view = null;
		this.page = null;
		this.problem = null;
		await this.open();
	}

	// --- Songs ---

	get query(): CatalogQuery {
		return {
			sourceId: this.sourceId ?? 0,
			gid: this.gid,
			...(this.albumKey === null ? {} : { albumKey: this.albumKey }),
			...$state.snapshot(this.filters)
		};
	}

	async reload() {
		if (this.sourceId === null) return;
		const request = ++this.#latestTabRequest;
		const [view] = await Promise.all([
			this.#ipcActions.getCatalogTab(this.sourceId, this.gid),
			this.loadSongs()
		]);
		if (request === this.#latestTabRequest) this.view = view;
	}

	async loadSongs(): Promise<void> {
		if (this.sourceId === null) return;
		const request = ++this.#latestSongsRequest;
		const page = await this.#ipcActions.getCatalogSongs(
			this.query,
			SONGS_PER_PAGE,
			this.pageIndex * SONGS_PER_PAGE
		);
		if (request !== this.#latestSongsRequest) return;
		const lastPage = Math.max(Math.ceil(page.total / SONGS_PER_PAGE) - 1, 0);
		if (this.pageIndex > lastPage) {
			// A refresh or a filter left fewer songs.
			this.pageIndex = lastPage;
			return this.loadSongs();
		}
		this.page = page;
	}

	async showPage(pageIndex: number) {
		this.pageIndex = pageIndex;
		await this.loadSongs();
	}

	async selectAlbum(key: string | null) {
		this.albumKey = key;
		await this.showPage(0);
	}

	async setFilters(filters: Partial<CatalogFilters>) {
		Object.assign(this.filters, filters);
		await this.showPage(0);
	}

	setSearch(search: string) {
		this.filters.search = search;
		clearTimeout(this.#searchTimer);
		this.#searchTimer = setTimeout(() => void this.showPage(0), SEARCH_DELAY);
	}

	clearFilters() {
		return this.setFilters(noFilters);
	}

	// --- Downloads ---

	downloadOf(songKey: string) {
		return this.downloads.findLast(
			(download) => download.sourceId === this.sourceId && download.songKey === songKey
		);
	}

	// Downloads the given songs, or without any, all that the filters match. It first asks
	// where the songs of each new album should go. Returns how many downloads it started.
	async download(songKeys: string[] | null): Promise<number> {
		if (songKeys?.length === 0) return 0;
		const input = { query: this.query, songKeys: songKeys ?? [] };
		for (;;) {
			const { started, unmappedAlbums } = await this.#ipcActions.startCatalogDownloads(input);
			if (unmappedAlbums.length === 0) {
				await this.loadDownloads();
				return started;
			}
			// Ask about one album at a time.
			const { sourceId, gid } = input.query;
			if (!(await this.#askForAlbum(unmappedAlbums[0], unmappedAlbums.length, sourceId, gid))) {
				return 0;
			}
		}
	}

	async changeAlbum(album: CatalogAlbum) {
		if (this.sourceId === null) return;
		await this.#askForAlbum(album, 1, this.sourceId, this.gid);
	}

	#askForAlbum(album: CatalogAlbum, remaining: number, sourceId: number, gid: string) {
		this.albumQuestion?.settle(false);
		return new Promise<boolean>((resolve) => {
			this.albumQuestion = {
				album,
				remaining,
				sourceId,
				gid,
				settle: (answered) => {
					this.albumQuestion = null;
					resolve(answered);
				}
			};
		});
	}

	// Answers the open question with a local album, or with null for a new one. The first
	// successful download creates that.
	async chooseAlbum(localAlbumId: number | null) {
		const question = this.albumQuestion;
		if (!question) return;
		const { sourceId, gid, album } = question;
		await this.#ipcActions.chooseCatalogAlbum(sourceId, gid, album.key, localAlbumId);
		question.settle(true);
		await this.reload();
	}

	// Many songs can finish in quick succession, so this waits a moment for more.
	#scheduleReload() {
		this.#reloadTimer ??= setTimeout(() => {
			this.#reloadTimer = undefined;
			void this.#onLibraryChange();
			void this.reload();
		}, RELOAD_DELAY);
	}

	// Asks which artists the waiting downloads mean.
	askForArtists() {
		this.#artistsPostponed = false;
		this.artistQuestion ??= [
			...new Set(this.downloads.filter(isWaiting).flatMap((download) => download.unmappedArtists))
		];
	}

	// Closes the question. Its downloads wait until the user comes back to it or cancels them.
	postponeArtists() {
		this.artistQuestion = null;
		this.#artistsPostponed = true;
	}

	async resolveArtists(mapping: ArtistMapping) {
		this.artistQuestion = null;
		try {
			await this.#ipcActions.resolveCatalogArtists(mapping);
		} finally {
			// Asks again if more downloads came to wait in the meantime.
			await this.loadDownloads();
		}
	}

	async cancelDownloads(ids: number[]) {
		await this.#ipcActions.cancelCatalogDownloads(ids);
	}

	async clearFinished() {
		await this.#ipcActions.clearFinishedCatalogDownloads();
		await this.loadDownloads();
	}
}
