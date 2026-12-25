import type { CatalogDownload, CatalogSong } from '$lib/ipc';

const relativeTime = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });

export function formatAge(unixSeconds: number, now = Date.now()): string {
	const seconds = Math.max(now / 1000 - unixSeconds, 0);
	if (seconds < 60) return 'just now';
	if (seconds < 3600) return relativeTime.format(-Math.floor(seconds / 60), 'minute');
	if (seconds < 86400) return relativeTime.format(-Math.floor(seconds / 3600), 'hour');
	return relativeTime.format(-Math.floor(seconds / 86400), 'day');
}

export function formatMegabytes(bytes: number): string {
	return `${(bytes / 1e6).toFixed(1)} MB`;
}

// The share of a download that has arrived, or null when the host doesn't tell its size.
export function progressOf({ received, total }: CatalogDownload): number | null {
	return total > 0 ? Math.min((received / total) * 100, 100) : null;
}

export type SongState = 'inLibrary' | 'downloadable' | 'browserOnly' | 'noLink';

export function songState({ librarySongId, links }: CatalogSong): SongState {
	if (librarySongId !== null) return 'inLibrary';
	if (links.some((link) => link.downloadable)) return 'downloadable';
	return links.length > 0 ? 'browserOnly' : 'noLink';
}

export function downloadAllLabel(count: number): string {
	return count === 1 ? 'Download 1 song' : `Download all ${plural(count, 'song')}`;
}

export function plural(count: number, noun: string): string {
	return `${count.toLocaleString('en')} ${noun}${count === 1 ? '' : 's'}`;
}
