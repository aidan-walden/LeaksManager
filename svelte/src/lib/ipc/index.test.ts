import { File as NodeFile } from 'node:buffer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as Service from './generated/leaks-manager/internal/app/service';
import { getRawIpcBindings } from './bindings';
import { RuntimeErrorNotifier } from '$lib/errors/runtime-error';
import { createIpcActions } from '$lib/services/ipc-actions.svelte';

vi.mock('./generated/leaks-manager/internal/app/service', () => ({
	UpdateSong: vi.fn(),
	GetSongsReadable: vi.fn(),
	CreateSongsWithMetadata: vi.fn(),
	UploadAndExtractMetadata: vi.fn()
}));

describe('ipc actions', () => {
	let runtimeErrors: RuntimeErrorNotifier;
	let notifySpy: ReturnType<typeof vi.spyOn>;
	let ipcActions: ReturnType<typeof createIpcActions>;

	beforeEach(() => {
		vi.clearAllMocks();
		runtimeErrors = new RuntimeErrorNotifier();
		notifySpy = vi.spyOn(runtimeErrors, 'notify').mockImplementation(() => {});
		ipcActions = createIpcActions(runtimeErrors);
	});

	it('forwards all arguments and returns the result', async () => {
		vi.mocked(Service.GetSongsReadable).mockResolvedValue([]);

		await expect(ipcActions.getSongsReadable(25, 50)).resolves.toEqual([]);

		expect(Service.GetSongsReadable).toHaveBeenCalledWith(25, 50);
	});

	it('reports runtime failures before rethrowing', async () => {
		const error = new Error('boom');
		vi.mocked(Service.UpdateSong).mockRejectedValue(error);

		await expect(
			ipcActions.updateSong({ id: 1, name: 'Track', artistIds: [], producerIds: [] })
		).rejects.toThrow('boom');

		expect(notifySpy).toHaveBeenCalledWith(error, 'UpdateSong');
	});
});

describe('import bindings', () => {
	// jsdom's File can't be read as an ArrayBuffer.
	const makeFile = (content: Uint8Array | string, name: string) =>
		new NodeFile([content], name) as unknown as File;
	const fetchMock = vi.fn();

	beforeEach(() => {
		vi.clearAllMocks();
		fetchMock.mockReset().mockResolvedValue(new Response(null, { status: 204 }));
		vi.stubGlobal('fetch', fetchMock);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("sends null for artists to create, which is Go's 'CREATE_NEW'", async () => {
		const input = { filesData: [], artistMapping: { New: 'CREATE_NEW', Known: 7 } as const };

		await getRawIpcBindings().CreateSongsWithMetadata({ ...input, useEmbeddedArtwork: true });

		expect(Service.CreateSongsWithMetadata).toHaveBeenCalledWith({
			filesData: [],
			artistMapping: { New: null, Known: 7 },
			useEmbeddedArtwork: true
		});
	});

	it('uploads a file in ordered chunks, then refers to it by ID', async () => {
		const content = new Uint8Array(1_200_000).map((_, i) => i % 251);

		await getRawIpcBindings().UploadAndExtractMetadata([makeFile(content, 'a.mp3')], 3);

		const urls = new Set(fetchMock.mock.calls.map(([url]) => url));
		expect(urls.size).toBe(1);
		const uploadId = [...urls][0].replace('/staged-uploads/', '');
		expect(Service.UploadAndExtractMetadata).toHaveBeenCalledWith(
			[{ filename: 'a.mp3', uploadId }],
			3
		);
		const chunks = fetchMock.mock.calls.map(([, init]) => new Uint8Array(init.body));
		expect(chunks.map((chunk) => chunk.length)).toEqual([524288, 524288, 151424]);
		expect(Buffer.concat(chunks).equals(Buffer.from(content))).toBe(true);
	});

	it('stops when a chunk is refused or a file is empty', async () => {
		fetchMock.mockResolvedValue(new Response('no space', { status: 500 }));
		const upload = (file: File) => getRawIpcBindings().UploadAndExtractMetadata([file], null);

		await expect(upload(makeFile('x', 'a.mp3'))).rejects.toThrow('a.mp3: no space');
		await expect(upload(makeFile('', 'b.mp3'))).rejects.toThrow('b.mp3 is empty');
		expect(Service.UploadAndExtractMetadata).not.toHaveBeenCalled();
	});

	it('discards the files that did arrive when another one fails', async () => {
		const files = [makeFile('x', 'a.mp3'), makeFile('', 'b.mp3')];

		await expect(getRawIpcBindings().UploadAndExtractMetadata(files, null)).rejects.toThrow(
			'b.mp3 is empty'
		);

		const urls = (method: string) =>
			fetchMock.mock.calls.filter(([, init]) => init.method === method).map(([url]) => url);
		expect(urls('POST')).toHaveLength(1);
		expect(urls('DELETE')).toContain(urls('POST')[0]);
	});
});
