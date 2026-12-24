import type { StagedUpload } from './generated/leaks-manager/internal/app/models';

// WebView2 drops request bodies over about 2 MB, and Go refuses chunks over 1 MiB.
const CHUNK_BYTES = 512 * 1024;

// Sends a file's content to Go ahead of the call that uses it. It is too big to be an
// argument: Wails rejects calls over 64 MiB. See internal/app/staged.go.
export async function stageUpload(file: File): Promise<StagedUpload> {
	if (file.size === 0) throw new Error(`${file.name} is empty`);

	const uploadId = crypto.randomUUID();
	// Go appends the chunks in the order they arrive, so send them one at a time.
	for (let start = 0; start < file.size; start += CHUNK_BYTES) {
		const response = await fetch(`/staged-uploads/${uploadId}`, {
			method: 'POST',
			body: await file.slice(start, start + CHUNK_BYTES).arrayBuffer()
		});
		if (!response.ok) throw new Error(`Failed to upload ${file.name}: ${await response.text()}`);
	}
	return { filename: file.name, uploadId };
}
