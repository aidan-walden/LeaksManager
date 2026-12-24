import * as Service from './generated/leaks-manager/internal/app/service';
import { stageUpload } from './stage-upload';
import type { CreateSongsInput, Result } from './types';

type GoService = typeof Service;
type GoBindings = {
	[K in keyof GoService]: (
		...args: Parameters<GoService[K]>
	) => Promise<Result<Awaited<ReturnType<GoService[K]>>>>;
};

// The Go service, except where the renderer's types differ from Go's.
export type RawIpcBindings = Omit<
	GoBindings,
	'UploadAndExtractMetadata' | 'CreateSongsWithMetadata'
> & {
	UploadAndExtractMetadata(
		files: File[],
		albumId: number | null
	): ReturnType<GoBindings['UploadAndExtractMetadata']>;
	CreateSongsWithMetadata(
		input: CreateSongsInput
	): ReturnType<GoBindings['CreateSongsWithMetadata']>;
};

const bindings: RawIpcBindings = {
	...(Service as GoBindings),
	async UploadAndExtractMetadata(files, albumId) {
		const staged = await Promise.all(files.map(stageUpload));
		return (Service as GoBindings).UploadAndExtractMetadata(staged, albumId);
	},
	CreateSongsWithMetadata(input) {
		const artistMapping = Object.fromEntries(
			Object.entries(input.artistMapping).map(([name, artist]) => [
				name,
				artist === 'CREATE_NEW' ? null : artist
			])
		);
		return (Service as GoBindings).CreateSongsWithMetadata({ ...input, artistMapping });
	}
};

export function getRawIpcBindings(): RawIpcBindings {
	return bindings;
}
