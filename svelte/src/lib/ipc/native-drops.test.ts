import { afterEach, expect, it, vi } from 'vitest';
import { onNativeDrop } from './native-drops';

const runtime = vi.hoisted(() => ({
	emit: (_event: { data: unknown }): void => {},
	stop: vi.fn()
}));

vi.mock('@wailsio/runtime', () => ({
	Events: {
		On: (_name: string, callback: (event: { data: unknown }) => void) => {
			runtime.emit = callback;
			return runtime.stop;
		}
	}
}));

afterEach(() => vi.unstubAllGlobals());

function drop(zone: string): (() => Promise<File[]>) | undefined {
	let read: (() => Promise<File[]>) | undefined;
	onNativeDrop('songs', (readFiles) => (read = readFiles));
	runtime.emit({ data: { zone, files: [{ id: 'abc', name: 'track.mp3' }] } });
	return read;
}

it('turns dropped files into File objects', async () => {
	const fetch = vi.fn(
		async () => new Response('song', { headers: { 'Content-Type': 'audio/mpeg' } })
	);
	vi.stubGlobal('fetch', fetch);

	const files = await drop('songs')!();

	expect(fetch).toHaveBeenCalledWith('/dropped-files/abc');
	expect(files).toHaveLength(1);
	expect(files[0]).toMatchObject({ name: 'track.mp3', type: 'audio/mpeg' });
});

it('ignores drops on other zones', () => {
	expect(drop('album-1')).toBeUndefined();
});

it('says which file could not be read', async () => {
	vi.stubGlobal('fetch', async () => new Response('not a file\n', { status: 404 }));
	await expect(drop('songs')!()).rejects.toThrow("Can't import track.mp3: not a file");
});
