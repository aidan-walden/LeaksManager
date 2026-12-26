import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Upgrade } from '$lib/ipc';
import UpgradeChoiceDialog from './upgrade-choice-dialog.svelte';

const upgrade = (more: Partial<Upgrade> = {}) =>
	({
		id: 1,
		title: 'A Song',
		artist: 'Star',
		yours: { path: 'uploads/a.mp3', format: 'MP3', kbps: 320, seconds: 171 },
		theirs: { path: 'uploads/b.mp3', format: 'MP3', kbps: 320, seconds: 180 },
		offset: 0,
		decision: {
			yours: { pluses: ['May sound better'], minuses: ['Missing the last 9 seconds'] },
			theirs: { pluses: ['Complete'], minuses: ['May sound worse'] },
			extras: [{ inTheirs: true, at: 169, label: 'Hear the end' }]
		},
		canTag: true,
		icloud: '',
		...more
	}) as unknown as Upgrade;

const answers = {
	onKeep: vi.fn(),
	onUse: vi.fn(),
	onLater: vi.fn(),
	onShowChange: vi.fn(),
	onNext: vi.fn(),
	onClose: vi.fn()
};
let mounted: Record<string, unknown>;

async function open(more: Record<string, unknown> = {}) {
	mounted = mount(UpgradeChoiceDialog, {
		target: document.body,
		props: {
			upgrade: upgrade(),
			state: 'current',
			position: 1,
			total: 4,
			busy: false,
			...answers,
			...more
		} as never
	});
	flushSync();
	await new Promise((resolve) => setTimeout(resolve, 30));
}
const text = () => document.querySelector('[role=dialog]')!.textContent!.replace(/\s+/g, ' ');
const button = (label: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

beforeEach(() => {
	vi.clearAllMocks();
	vi.stubGlobal(
		'fetch',
		vi.fn(() => new Promise(() => {}))
	);
	vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {});
});
afterEach(async () => {
	await unmount(mounted);
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

it('shows both files, with what each one has', async () => {
	await open();
	const [yours, theirs] = [...document.querySelectorAll('section')];
	expect(yours.getAttribute('aria-label')).toBe('Your copy');
	expect(yours.textContent).toContain('MP3, 320 kbps, 2:51');
	expect(yours.textContent).toContain('Missing the last 9 seconds');
	expect(yours.textContent).not.toContain('Hear the end');
	expect(theirs.textContent).toContain('Complete');
	expect(theirs.textContent).toContain('Hear the end');
	expect(text()).toContain('1 of 4 · Star');
	expect(text()).not.toContain('play count');
});

it('warns about iCloud and the format in the same dialog', async () => {
	await open({ upgrade: upgrade({ icloud: 'replaced', canTag: false }), total: 1 });
	expect(text()).toContain('play count');
	expect(text()).toContain("can't carry the title");
	expect(text()).not.toContain('1 of 1');
});

it('preselects no answer, and takes each one once', async () => {
	await open();
	expect(document.activeElement?.textContent).toContain('Which file of “A Song”');
	for (const [label, answer] of [
		['Keep mine', answers.onKeep],
		['Use the sheet’s file', answers.onUse],
		['Decide later', answers.onLater]
	] as const) {
		button(label)!.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
		button(label)!.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 2 }));
		expect(answer).toHaveBeenCalledTimes(1);
	}
});

it('closes with Escape, without another answer', async () => {
	await open();
	document.activeElement!.dispatchEvent(
		new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
	);
	await vi.waitFor(() => expect(answers.onClose).toHaveBeenCalledTimes(1));
	expect(answers.onKeep).not.toHaveBeenCalled();
	expect(answers.onUse).not.toHaveBeenCalled();
});

it.each([
	['changed', 'Show it as it is now', 'look at it again'],
	['gone', 'Next song', 'nothing to choose']
])('takes no answer for an offer that is %s', async (state, label, says) => {
	await open({ state });
	expect(document.querySelector('[role=alert]')?.textContent).toContain(says);
	expect(text()).not.toContain('then choose');
	expect(button('Keep mine')).toBeUndefined();
	expect(button('Use the sheet’s file')).toBeUndefined();
	expect(button(label)).toBeDefined();
});
