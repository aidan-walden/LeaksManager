import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { CatalogAlbum, CatalogSong } from '$lib/ipc';
import ArtistMappingDialog from './artist-mapping-dialog.svelte';
import ArtworkChoiceDialog from './artwork-choice-dialog.svelte';
import AlbumMappingDialog from './catalog/album-mapping-dialog.svelte';
import SongRow from './catalog/song-row.svelte';

let mounted: Record<string, unknown> | undefined;

function show<Props extends Record<string, unknown>>(component: Component<Props>, props: Props) {
	mounted = mount(component, { target: document.body, props });
	flushSync();
}

async function pressEscape() {
	// The dialog starts to listen a moment after it opens.
	await new Promise((resolve) => setTimeout(resolve, 20));
	document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
	await new Promise((resolve) => setTimeout(resolve, 20));
	flushSync();
}

function clickButton(label: string) {
	const buttons = [...document.querySelectorAll('button')];
	buttons.find((button) => button.textContent?.trim() === label)!.click();
	flushSync();
}

afterEach(async () => {
	if (mounted) await unmount(mounted);
	mounted = undefined;
	document.body.innerHTML = '';
});

describe('closing a dialog without an answer', () => {
	const props = () => ({
		open: true,
		unmappedArtists: ['Someone'],
		existingArtists: [],
		cancelLabel: 'Later',
		onResolve: vi.fn(),
		onCancel: vi.fn()
	});

	it('is the same with Escape as with the button when mapping artists', async () => {
		const escaped = props();
		show(ArtistMappingDialog, escaped);
		await pressEscape();
		expect(escaped.onCancel).toHaveBeenCalledTimes(1);
		expect(escaped.onResolve).not.toHaveBeenCalled();
		await unmount(mounted!);

		const clicked = props();
		show(ArtistMappingDialog, clicked);
		clickButton('Later');
		expect(clicked.onCancel).toHaveBeenCalledTimes(1);
	});

	it('does not count an answer as closing', async () => {
		const answered = props();
		show(ArtistMappingDialog, answered);
		clickButton('OK');
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(answered.onResolve).toHaveBeenCalledWith({ Someone: 'CREATE_NEW' });
		expect(answered.onCancel).not.toHaveBeenCalled();
	});

	it('is not possible while an import waits for the artwork choice', async () => {
		const onChoice = vi.fn();
		show(ArtworkChoiceDialog, { open: true, filesWithArtwork: 1, onChoice });
		await pressEscape();
		expect(document.body.textContent).toContain('Embedded Artwork Found');
		clickButton('Use Embedded Artwork');
		expect(onChoice).toHaveBeenCalledWith(true);
	});

	it('cancels the question about an album', async () => {
		const onCancel = vi.fn();
		const album = { key: 'a', name: 'A', artists: ['X'] } as unknown as CatalogAlbum;
		show(AlbumMappingDialog, {
			album,
			remaining: 1,
			localAlbums: [],
			defaultThumbnail: '/x.png',
			onChoose: vi.fn(),
			onCancel
		});
		await pressEscape();
		expect(onCancel).toHaveBeenCalledTimes(1);
	});
});

it('shows a song with the same marker twice', () => {
	const song: CatalogSong = {
		key: 'k',
		title: 'Foo',
		artists: [],
		features: ['Bex'],
		producers: [],
		engineers: [],
		altTitles: [],
		markers: ['⭐', '⭐'],
		albumKey: '',
		albumName: '',
		section: '',
		notes: '',
		length: '',
		recordedDate: '',
		surfacedDate: '',
		type: '',
		availability: '',
		quality: '',
		links: [],
		librarySongId: null
	};
	show(SongRow, {
		song,
		download: undefined,
		showAlbum: false,
		selected: false,
		onSelect: vi.fn(),
		onDownload: vi.fn()
	});
	expect(document.body.textContent?.match(/⭐/g)).toHaveLength(2);
	expect(document.body.textContent).toContain('Unknown artist, Bex');
});
