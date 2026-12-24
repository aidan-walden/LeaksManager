import { Browser } from '@wailsio/runtime';

function isExternal(url: URL): boolean {
	// Not `origin`: it is "null" for the wails:// scheme.
	return url.protocol !== location.protocol || url.host !== location.host;
}

function openInBrowser(url: URL): void {
	if (/^https?:$/.test(url.protocol)) void Browser.OpenURL(url.href);
}

// Keeps the webview on the app: links to other sites open in the user's browser, and
// nothing opens a second webview window. Returns a function that removes the listeners.
export function keepWebviewOnApp(): () => void {
	const onClick = (event: MouseEvent) => {
		const anchor = event.target instanceof Element ? event.target.closest('a') : null;
		if (!anchor?.href) return;
		const url = new URL(anchor.href, location.href);
		if (!isExternal(url)) return;
		event.preventDefault();
		openInBrowser(url);
	};
	// Dropping a link or file on the page would navigate to it. Drop zones stop the event
	// before it gets here.
	const onDrag = (event: DragEvent) => {
		const types = event.dataTransfer?.types ?? [];
		if (types.includes('Files') || types.includes('text/uri-list')) event.preventDefault();
	};
	const originalOpen = window.open;
	window.open = (target) => {
		if (target) {
			const url = new URL(target, location.href);
			if (isExternal(url)) openInBrowser(url);
		}
		return null;
	};

	window.addEventListener('click', onClick, true);
	window.addEventListener('auxclick', onClick, true);
	window.addEventListener('dragover', onDrag);
	window.addEventListener('drop', onDrag);
	return () => {
		window.open = originalOpen;
		window.removeEventListener('click', onClick, true);
		window.removeEventListener('auxclick', onClick, true);
		window.removeEventListener('dragover', onDrag);
		window.removeEventListener('drop', onDrag);
	};
}
