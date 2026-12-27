import { plural } from '$lib/features/catalog/format';
import type { Upgrade, UpgradeCandidate, UpgradeCandidates, UpgradeCheck } from '$lib/ipc';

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
			if (check.total > 0) {
				return `Looking through the sheets: song ${check.done + 1} of ${check.total}`;
			}
			return check.chosen > 0
				? 'Looking through the sheets…'
				: 'Getting the latest version of your sheets…';
		case 'downloading':
			return `Downloading and comparing: song ${Math.min(check.done + 1, check.total)} of ${check.total}`;
		case 'waiting':
			// The user chose from what the sheets listed before.
			if (check.chosen > 0) {
				return (
					`Your sheets list more files now. To compare ${plural(check.total, 'song')}, the app ` +
					`has to download up to ${plural(check.files, 'file')}.`
				);
			}
			return (
				`${plural(check.total, 'song')} may have a better version. To compare them, the app ` +
				`has to download up to ${plural(check.files, 'file')}.`
			);
		default:
			return '';
	}
}

// What came of a check that is over.
export function describeResult(check: UpgradeCheck, offers: number): string {
	if (check.chosen === 0) {
		return offers === 0
			? 'The check is done. No song has a better version in your sheets.'
			: 'The check is done.';
	}
	if (!check.finished) return 'The check stopped. The songs that are left are still selected.';
	if (check.total === 0) return 'None of the chosen songs has anything new to compare.';
	const others = check.chosen > check.total ? ' The others have nothing new to compare.' : '';
	return `The check of ${plural(check.total, 'chosen song')} is done.${others}`;
}

const candidateLabels: Record<UpgradeCandidate['state'], string> = {
	new: '',
	more: 'More to compare',
	failed: "Couldn't be checked before",
	broken: "The link didn't work before",
	done: 'Up to date'
};

export function candidateLabel({ state, offered }: UpgradeCandidate): string {
	return state === 'done' && offered ? 'Up to date, has an upgrade' : candidateLabels[state];
}

export function describeClaim({
	sheetTitle,
	sheetName,
	quality,
	availability,
	length
}: UpgradeCandidate): string {
	const claims = [quality, availability, length].filter(Boolean).join(', ');
	return `“${sheetTitle}” in ${sheetName}${claims && `: ${claims}`}`;
}

// Never a size, because the sheets don't tell it.
export function describeDownloads(files: number): string {
	if (files === 0) return 'Nothing to download';
	return files === 1 ? '1 file' : `Up to ${plural(files, 'file')}`;
}

// Why there is nothing to choose from.
export function describeNoCandidates({ librarySongs, sheetSongs }: UpgradeCandidates): string {
	if (librarySongs === 0) return 'Your library has no songs yet.';
	if (sheetSongs === 0) return 'Open a tab with songs in the catalog first.';
	return 'Your sheets list no file that may be better than yours.';
}

// Collects the sentences that apply to some of the upgrades.
function collect(upgrades: Upgrade[]) {
	const texts: string[] = [];
	const add = (test: (upgrade: Upgrade) => boolean, text: string) => {
		const n = upgrades.filter(test).length;
		if (n > 0) texts.push(upgrades.length === 1 ? text : `${plural(n, 'song')}: ${text}`);
	};
	return { texts, add };
}

// What the user has to know before the files are swapped, besides what the list shows.
export function upgradeWarnings(upgrades: Upgrade[]): string[] {
	const { texts, add } = collect(upgrades);

	add(
		({ drawbacks, canTag }) => drawbacks.length > (canTag ? 0 : 1),
		'The new file is worse in some way. See its drawbacks in the list.'
	);
	add(
		({ certainty }) => certainty === 'uncertain' || certainty === 'unchecked',
		"The app isn't certain that the new file is the same recording and better. Listen to it first."
	);
	return [...texts, ...upgradeEffects(upgrades)];
}

// Go converts what takes no tags and can't be uploaded to iCloud.
export function isConverted({ canTag, theirs }: Upgrade): boolean {
	return canTag && (theirs?.format === 'WAV' || theirs?.format === 'AIFF');
}

// What a swap does besides changing the sound.
export function upgradeEffects(upgrades: Upgrade[]): string[] {
	const { texts, add } = collect(upgrades);
	add(
		isConverted,
		'The app saves WAV and AIFF files as ALAC (.m4a). That sounds exactly the same, and can carry the title, artwork and other details.'
	);
	add(
		({ canTag }) => !canTag,
		"The new format can't carry the title, artwork and other details. They stay in this app only."
	);
	add(
		({ icloud }) => icloud === 'replaced',
		'The next sync uploads the new audio to iCloud as a new track, and then deletes the old one there. ' +
			'The song loses its play count, its place in Apple Music playlists and maybe its rating. Undoing the upgrade doesn’t bring those back. ' +
			'On other computers with Leaks Manager, the song arrives as a new one. ' +
			'If the app isn’t certain that the old track is this song, it leaves iCloud as it is and tells you.'
	);
	add(
		({ icloud }) => icloud === 'format',
		"iCloud doesn't take the new format, so the old audio stays there."
	);
	add(
		({ icloud }) => icloud === 'unknown',
		"The app doesn't know which song in iCloud this is, so the old audio stays there."
	);
	add(
		({ inMusicApp }) => inMusicApp,
		'The Music app on this Mac keeps the old audio, and the old file stays where it is for that.'
	);
	return texts;
}
