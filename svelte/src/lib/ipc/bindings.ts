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
	'UploadAndExtractMetadata' | 'CreateSongsWithMetadata' | 'ResolveCatalogArtists'
> & {
	UploadAndExtractMetadata(
		files: File[],
		albumId: number | null
	): ReturnType<GoBindings['UploadAndExtractMetadata']>;
	CreateSongsWithMetadata(
		input: CreateSongsInput
	): ReturnType<GoBindings['CreateSongsWithMetadata']>;
	// A null mapping cancels the downloads that wait for one.
	ResolveCatalogArtists(mapping: ArtistMapping | null): Promise<void>;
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
		return Service.ResolveCatalogArtists(mapping && toGoMapping(mapping));
	}
};

export function getRawIpcBindings(): RawIpcBindings {
	return bindings;
}
