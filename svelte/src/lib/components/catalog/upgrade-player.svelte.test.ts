import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import UpgradePlayer from './upgrade-player.svelte';

let mounted: Record<string, unknown>;
const play = vi.fn(async function (this: HTMLAudioElement) {
	this.dispatchEvent(new Event('play'));
});
const pause = vi.fn(function (this: HTMLAudioElement) {
	this.dispatchEvent(new Event('pause'));
});

const players = () => [...document.querySelectorAll('audio')];
const button = (label: string) =>
	[...document.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === label || b.getAttribute('aria-label') === label
	)!;
const click = (label: string) => {
	button(label).click();
	flushSync();
};
// What a browser reports once it has read enough of the file.
const load = (player: HTMLAudioElement, duration: number) => {
	Object.defineProperty(player, 'duration', { value: duration, configurable: true });
	player.dispatchEvent(new Event('loadedmetadata'));
	flushSync();
};

beforeEach(async () => {
	vi.clearAllMocks();
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => ({ ok: true, blob: async () => new Blob(['x']) }))
	);
	Object.assign(URL, { createObjectURL: () => 'blob:x', revokeObjectURL: () => {} }); // jsdom has none
	vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(play);
	vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(pause);
	mounted = mount(UpgradePlayer, {
		target: document.body,
		props: { yours: 'uploads/a.mp3', theirs: 'uploads/b.mp3', offset: 5 }
	});
	await new Promise((resolve) => setTimeout(resolve, 20));
	flushSync();
});

afterEach(async () => {
	await unmount(mounted);
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

it('goes on at the same moment of the song in the other file', () => {
	const [yours, theirs] = players();
	load(yours, 100);
	load(theirs, 105);
	theirs.currentTime = 42;
	click('Play');
	click('Yours');
	expect(yours.currentTime).toBe(37);
	expect(play.mock.contexts.at(-1)).toBe(yours);
	click('New');
	expect(theirs.currentTime).toBe(42);
});

it('waits for the other file instead of starting over', () => {
	const [yours, theirs] = players();
	load(theirs, 105);
	theirs.currentTime = 42;
	click('Play');
	click('Yours');
	expect(play).toHaveBeenCalledTimes(1);
	expect(document.body.textContent).toContain('Loading');
	load(yours, 100);
	expect(yours.currentTime).toBe(37);
	expect(play.mock.contexts.at(-1)).toBe(yours);
});

it('keeps the moment when the user goes back before the other file is there', () => {
	const [, theirs] = players();
	load(theirs, 105);
	theirs.currentTime = 42;
	click('Yours');
	click('New');
	expect(theirs.currentTime).toBe(42);
	expect(play).not.toHaveBeenCalled();
});

it('plays a part that only one file has, also before it is loaded', () => {
	const [yours, theirs] = players();
	const { listen } = mounted as { listen: (side: string, at: number) => void };
	load(theirs, 105);
	listen('theirs', 90);
	flushSync();
	expect(theirs.currentTime).toBe(90);
	expect(play.mock.contexts.at(-1)).toBe(theirs);
	listen('yours', 0);
	flushSync();
	expect(pause.mock.contexts.at(-1)).toBe(theirs);
	expect(play).toHaveBeenCalledTimes(1);
	load(yours, 100);
	expect(play.mock.contexts.at(-1)).toBe(yours);
	expect(yours.currentTime).toBe(0);
});

it('makes a system that says 0 seconds find out the length', async () => {
	const [, theirs] = players();
	load(theirs, 0);
	expect(theirs.currentTime).toBeGreaterThan(0);
	expect(document.body.textContent).toContain('Loading');
	Object.defineProperty(theirs, 'duration', { value: 105, configurable: true });
	await new Promise((resolve) => setTimeout(resolve, 80)); // without any event
	flushSync();
	expect(document.body.textContent).toContain('1:45');
	click('Play');
	expect(play.mock.contexts.at(-1)).toBe(theirs);
});

it('tries a file in other ways before it gives up', async () => {
	const [, theirs] = players();
	const reload = vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {});
	const fail = async () => {
		theirs.dispatchEvent(new Event('error'));
		await new Promise((resolve) => setTimeout(resolve, 20));
		flushSync();
	};
	expect(theirs.getAttribute('src')).toBe('/uploads/b.mp3');
	await fail();
	expect(reload.mock.contexts).toEqual([theirs]);
	expect(fetch).not.toHaveBeenCalled();
	await fail();
	expect(theirs.getAttribute('src')).toBe('blob:x');
	expect(document.querySelector('[role=alert]')).toBeNull();
	await fail();
	expect(document.querySelector('[role=alert]')?.textContent).toContain("can't play");
});

it('never loads forever', async () => {
	vi.useFakeTimers();
	const silent = mount(UpgradePlayer, {
		target: document.body,
		props: { yours: 'uploads/a.mp3', theirs: 'uploads/b.mp3', offset: 0 }
	});
	vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {});
	await vi.advanceTimersByTimeAsync(20_000);
	flushSync();
	vi.useRealTimers();
	expect(document.querySelector('[role=alert]')?.textContent).toContain("can't play");
	await unmount(silent);
});
