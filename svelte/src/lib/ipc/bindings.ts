import * as Service from './generated/leaks-manager/internal/app/service';
import { stageUploads } from './stage-upload';
import type { ArtistMapping, CreateSongsInput, Result } from './types';

type GoService = typeof Service;
type GoBindings = {
	[K in keyof GoService]: (
		...args: Result<Parameters<GoService[K]>>
	) => Promise<Result<Awaited<ReturnType<GoService[K]>>>>;
};

// The Go service, except where the renderer's types differ from Go's.
export type RawIpcBindings = Omit<
	GoBindings,
	| 'UploadAndExtractMetadata'
	| 'CreateSongsWithMetadata'
	| 'ResolveCatalogArtists'
	| 'UseFileForUpgrade'
> & {
	UploadAndExtractMetadata(
		files: File[],
		albumId: number | null
	): ReturnType<GoBindings['UploadAndExtractMetadata']>;
	CreateSongsWithMetadata(
		input: CreateSongsInput
	): ReturnType<GoBindings['CreateSongsWithMetadata']>;
	ResolveCatalogArtists(mapping: ArtistMapping): Promise<void>;
	UseFileForUpgrade(upgradeId: number, file: File): Promise<void>;
};

function toGoMapping(mapping: ArtistMapping): Record<string, number | null> {
	return Object.fromEntries(
		Object.entries(mapping).map(([name, artist]) => [name, artist === 'CREATE_NEW' ? null : artist])
	);
}

const bindings: RawIpcBindings = {
	...(Service as GoBindings),
	async UploadAndExtractMetadata(files, albumId) {
		const staged = await stageUploads(files);
		return (Service as GoBindings).UploadAndExtractMetadata(staged, albumId);
	},
	CreateSongsWithMetadata(input) {
		return (Service as GoBindings).CreateSongsWithMetadata({
			...input,
			artistMapping: toGoMapping(input.artistMapping)
		});
	},
	ResolveCatalogArtists(mapping) {
		return Service.ResolveCatalogArtists(toGoMapping(mapping));
	},
	async UseFileForUpgrade(upgradeId, file) {
		const [staged] = await stageUploads([file]);
		return Service.UseFileForUpgrade(upgradeId, staged);
	}
};

export function getRawIpcBindings(): RawIpcBindings {
	return bindings;
}
