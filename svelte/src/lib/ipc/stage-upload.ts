import type { StagedUpload } from './generated/leaks-manager/internal/app/models';

// WebView2 drops request bodies over about 2 MB, and Go refuses chunks over 1 MiB.
const CHUNK_BYTES = 512 * 1024;

const uploadUrl = (uploadId: string) => `/staged-uploads/${uploadId}`;

// Sends files to Go ahead of the call that uses them. They are too big to be arguments:
// Wails rejects calls over 64 MiB. See internal/app/staged.go.
export async function stageUploads(files: File[]): Promise<StagedUpload[]> {
	const staged = files.map((file) => ({ filename: file.name, uploadId: crypto.randomUUID() }));
	// Wait for every file, so that none is still arriving when a failure discards them.
	const results = await Promise.allSettled(
		files.map((file, i) => stageUpload(file, staged[i].uploadId))
	);
	const failed = results.find((result) => result.status === 'rejected');
	if (failed) {
		await Promise.allSettled(
			staged.map(({ uploadId }) => fetch(uploadUrl(uploadId), { method: 'DELETE' }))
		);
		throw failed.reason;
	}
	return staged;
}

async function stageUpload(file: File, uploadId: string): Promise<void> {
	if (file.size === 0) throw new Error(`${file.name} is empty`);

	// Go appends the chunks in the order they arrive, so send them one at a time.
	for (let start = 0; start < file.size; start += CHUNK_BYTES) {
		const response = await fetch(uploadUrl(uploadId), {
			method: 'POST',
			body: await file.slice(start, start + CHUNK_BYTES).arrayBuffer()
		});
		if (!response.ok) throw new Error(`Failed to upload ${file.name}: ${await response.text()}`);
	}
}
