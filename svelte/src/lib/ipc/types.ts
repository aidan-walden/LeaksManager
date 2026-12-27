import type * as Models from './generated/leaks-manager/internal/models/models';

// Wails types every Go slice as possibly null, and every enum as a TypeScript enum. The Go
// models promise never to send a null list, so drop that null, and use plain string unions
// without the empty value Wails adds.
type FromGo<T> = T extends string
	? Exclude<`${T}`, ''>
	: T extends (infer Item)[]
		? FromGo<Item>[]
		: T extends object
			? { [K in keyof T]: FromGo<ListNotNull<T[K]>> }
			: T;
type ListNotNull<T> = [Extract<T, unknown[]>] extends [never] ? T : Exclude<T, null>;

// The same, for the return type of a call.
export type Result<T> = FromGo<ListNotNull<T>>;

export type AlbumSummary = Result<Models.AlbumSummary>;
export type Artist = Result<Models.Artist>;
export type BatchResult = Result<Models.BatchResult>;
export type CatalogAlbum = Result<Models.CatalogAlbum>;
export type CatalogDownload = Result<Models.CatalogDownload>;
export type CatalogDownloadList = Result<Models.CatalogDownloadList>;
export type CatalogPreview = Result<Models.CatalogPreview>;
export type CatalogProblem = Result<Models.CatalogProblem>;
export type CatalogQuery = Result<Models.CatalogQuery>;
export type CatalogSong = Result<Models.CatalogSong>;
export type CatalogSongPage = Result<Models.CatalogSongPage>;
export type CatalogSource = Result<Models.CatalogSource>;
export type CatalogTab = Result<Models.CatalogTab>;
export type CatalogTabView = Result<Models.CatalogTabView>;
export type ICloudSyncStatus = Result<Models.ICloudSyncStatus>;
export type InitialData = Result<Models.InitialData>;
export type ProducerWithAliases = Result<Models.ProducerWithAliases>;
export type Settings = Result<Models.Settings>;
export type SongImportDraft = Result<Models.SongImportDraft>;
export type SongReadable = Result<Models.SongReadable>;
export type Upgrade = Result<Models.Upgrade>;
export type UpgradeCandidate = Result<Models.UpgradeCandidate>;
export type UpgradeCandidates = Result<Models.UpgradeCandidates>;
export type UpgradeCheck = Result<Models.UpgradeCheck>;
export type UpgradeList = Result<Models.UpgradeList>;

// 'CREATE_NEW' stands for a new artist with the parsed name. Go uses null for that.
export type ArtistMapping = Record<string, number | 'CREATE_NEW'>;
export type CreateSongsInput = Omit<
	Result<Models.CreateSongsWithMetadataInput>,
	'artistMapping'
> & { artistMapping: ArtistMapping };

// A small file, such as album art, that fits in a call's arguments.
export type FileUpload = { filename: string; base64Data: string };
