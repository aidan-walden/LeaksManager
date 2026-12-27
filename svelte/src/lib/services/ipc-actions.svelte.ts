import type { RuntimeErrorNotifier } from '$lib/errors/runtime-error';
import { getRawIpcBindings, type RawIpcBindings } from '$lib/ipc';

export function createIpcActions(runtimeErrors: RuntimeErrorNotifier) {
	// Wraps a raw IPC method so a failure shows a toast before it rejects.
	function action<K extends keyof RawIpcBindings>(name: K) {
		type Method = RawIpcBindings[K];
		return async (...args: Parameters<Method>): Promise<Awaited<ReturnType<Method>>> => {
			try {
				const method = getRawIpcBindings()[name] as unknown as (
					...args: Parameters<Method>
				) => ReturnType<Method>;
				return await method(...args);
			} catch (error) {
				runtimeErrors.notify(error, name);
				throw error;
			}
		};
	}

	return {
		createArtist: action('CreateArtist'),
		createAlbum: action('CreateAlbum'),
		updateAlbum: action('UpdateAlbum'),
		deleteAlbum: action('DeleteAlbum'),
		updateSong: action('UpdateSong'),
		deleteSong: action('DeleteSong'),
		uploadSongAgain: action('UploadSongAgain'),
		getSongsReadable: action('GetSongsReadable'),
		getSongsCount: action('GetSongsCount'),
		createProducerWithAliases: action('CreateProducerWithAliases'),
		updateProducerWithAliases: action('UpdateProducerWithAliases'),
		deleteProducer: action('DeleteProducer'),
		updateSettings: action('UpdateSettings'),
		cleanupFiles: action('CleanupFiles'),
		showInFileExplorer: action('ShowInFileExplorer'),
		uploadAlbumArt: action('UploadAlbumArt'),
		writeSongMetadata: action('WriteSongMetadata'),
		writeAlbumMetadata: action('WriteAlbumMetadata'),
		writeProducerMetadata: action('WriteProducerMetadata'),
		uploadAndExtractMetadata: action('UploadAndExtractMetadata'),
		createSongsWithMetadata: action('CreateSongsWithMetadata'),
		syncSongsToAppleMusic: action('SyncSongsToAppleMusic'),
		getCatalogSources: action('GetCatalogSources'),
		previewCatalogSource: action('PreviewCatalogSource'),
		addCatalogSource: action('AddCatalogSource'),
		setCatalogMainArtist: action('SetCatalogMainArtist'),
		removeCatalogSource: action('RemoveCatalogSource'),
		refreshCatalogTab: action('RefreshCatalogTab'),
		getCatalogTab: action('GetCatalogTab'),
		getCatalogSongs: action('GetCatalogSongs'),
		chooseCatalogAlbum: action('ChooseCatalogAlbum'),
		startCatalogDownloads: action('StartCatalogDownloads'),
		getCatalogDownloads: action('GetCatalogDownloads'),
		resolveCatalogArtists: action('ResolveCatalogArtists'),
		cancelCatalogDownloads: action('CancelCatalogDownloads'),
		clearFinishedCatalogDownloads: action('ClearFinishedCatalogDownloads'),
		getUpgrades: action('GetUpgrades'),
		getUpgradeCandidates: action('GetUpgradeCandidates'),
		startUpgradeCheck: action('StartUpgradeCheck'),
		startUpgradeCheckOf: action('StartUpgradeCheckOf'),
		continueUpgradeCheck: action('ContinueUpgradeCheck'),
		cancelUpgradeCheck: action('CancelUpgradeCheck'),
		applyUpgrades: action('ApplyUpgrades'),
		dismissUpgrades: action('DismissUpgrades'),
		decideUpgradesLater: action('DecideUpgradesLater'),
		useFileForUpgrade: action('UseFileForUpgrade'),
		undoUpgrade: action('UndoUpgrade'),
		deleteReplacedFiles: action('DeleteReplacedFiles'),
		getICloudSync: action('GetICloudSync'),
		setICloudSync: action('SetICloudSync'),
		getAppleAccount: action('GetAppleAccount'),
		signInToApple: action('SignInToApple'),
		useAppleSecurityKey: action('UseAppleSecurityKey'),
		submitAppleCode: action('SubmitAppleCode'),
		cancelAppleSignIn: action('CancelAppleSignIn'),
		signOutOfApple: action('SignOutOfApple')
	};
}

export type IpcActions = ReturnType<typeof createIpcActions>;
