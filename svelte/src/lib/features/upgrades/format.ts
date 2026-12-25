import { plural } from '$lib/features/catalog/format';
import type { Upgrade, UpgradeCheck } from '$lib/ipc';

export const certaintyLabels: Record<Upgrade['certainty'], string> = {
	confirmed: 'Better',
	uncertain: 'Not certain',
	tradeoff: 'Trade-off',
	unchecked: "Couldn't compare",
	browser: 'Not downloaded'
};

export function describeFile({ format, lossless, kbps, seconds }: Upgrade['yours']): string {
	const quality = lossless ? 'lossless' : kbps > 0 && `${kbps} kbps`;
	return [format, quality, seconds > 0 && formatTime(seconds)].filter(Boolean).join(', ');
}

export function formatTime(seconds: number): string {
	const whole = Math.max(Math.round(seconds), 0);
	return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, '0')}`;
}

export function describeCheck(check: UpgradeCheck): string {
	switch (check.state) {
		case 'searching':
			return check.total > 0
				? `Looking through the sheets: song ${check.done + 1} of ${check.total}`
				: 'Getting the latest version of your sheets…';
		case 'downloading':
			return `Downloading and comparing: song ${Math.min(check.done + 1, check.total)} of ${check.total}`;
		case 'waiting':
			return (
				`${plural(check.total, 'song')} may have a better version. To compare them, the app ` +
				`has to download up to ${plural(check.files, 'file')}.`
			);
		default:
			return '';
	}
}

// What the user has to know before the files are swapped, besides what the list shows.
export function upgradeWarnings(upgrades: Upgrade[]): string[] {
	const count = (test: (upgrade: Upgrade) => boolean) => upgrades.filter(test).length;
	const about = (n: number, text: string) =>
		upgrades.length === 1 ? text : `${plural(n, 'song')}: ${text}`;
	const warnings: string[] = [];
	const add = (n: number, text: string) => n > 0 && warnings.push(about(n, text));

	add(
		count(({ drawbacks, canTag }) => drawbacks.length > (canTag ? 0 : 1)),
		'The new file is worse in some way. See its drawbacks in the list.'
	);
	add(
		count(({ certainty }) => certainty === 'uncertain' || certainty === 'unchecked'),
		"The app isn't certain that the new file is the same recording and better. Listen to it first."
	);
	add(
		count(({ canTag }) => !canTag),
		"The new format can't carry the title, artwork and other details. They stay in this app only."
	);
	add(
		count(({ icloud }) => icloud === 'replaced'),
		'The next sync uploads the new audio to iCloud as a new track, and then deletes the old one there. ' +
			'The song loses its play count, its place in Apple Music playlists and maybe its rating. Undoing the upgrade doesn’t bring those back.'
	);
	add(
		count(({ icloud }) => icloud === 'format'),
		"iCloud doesn't take the new format, so the old audio stays there."
	);
	add(
		count(({ icloud }) => icloud === 'unknown'),
		"The app doesn't know which song in iCloud this is, so the old audio stays there."
	);
	add(
		count(({ inMusicApp }) => inMusicApp),
		'The Music app on this Mac keeps the old audio, and the old file stays where it is for that.'
	);
	return warnings;
}
