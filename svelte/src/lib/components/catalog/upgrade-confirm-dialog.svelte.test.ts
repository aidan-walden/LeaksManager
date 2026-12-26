import { flushSync, mount, unmount } from 'svelte';
import { expect, it } from 'vitest';
import type { Upgrade } from '$lib/ipc';
import UpgradeConfirmDialog from './upgrade-confirm-dialog.svelte';

const upgrade = (id: number) =>
	({
		id,
		title: `Song ${id}`,
		certainty: 'confirmed',
		drawbacks: [],
		canTag: true
	}) as unknown as Upgrade;

it.each([
	[1, false],
	[3, true]
])('says for %i songs whether to listen to some first', async (count, says) => {
	const mounted = mount(UpgradeConfirmDialog, {
		target: document.body,
		props: {
			upgrades: Array.from({ length: count }, (_, i) => upgrade(i)),
			onConfirm: () => {},
			onClose: () => {}
		}
	});
	flushSync();
	await new Promise((resolve) => setTimeout(resolve, 20));
	const text = document.body.textContent!.replace(/\s+/g, ' ');
	expect(text).toContain('Only the audio changes');
	expect(text.includes('can be wrong, so it’s worth listening to a few first')).toBe(says);
	await unmount(mounted);
});
