import { afterAll } from 'vitest';

// Newer versions of Node have a localStorage of their own, which hides the one of jsdom and is
// undefined without a command line flag.
if (!globalThis.localStorage) {
	const items = new Map<string, string>();
	Object.defineProperty(globalThis, 'localStorage', {
		value: {
			getItem: (key: string) => items.get(key) ?? null,
			setItem: (key: string, value: string) => void items.set(key, String(value)),
			removeItem: (key: string) => void items.delete(key),
			clear: () => items.clear()
		}
	});
}

// bits-ui restores the body's style 24 ms after a dialog closes. Without this, that can run after
// jsdom is gone, and fail a run in which all tests passed.
afterAll(() => new Promise((resolve) => setTimeout(resolve, 50)));
