import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { Browser } from '@wailsio/runtime';
import { keepWebviewOnApp } from './external-links';

vi.mock('@wailsio/runtime', () => ({ Browser: { OpenURL: vi.fn() } }));

let stop: () => void;

beforeEach(() => {
	vi.clearAllMocks();
	stop = keepWebviewOnApp();
});

afterEach(() => stop());

function click(href: string): MouseEvent {
	document.body.innerHTML = `<a href="${href}"><span>link</span></a>`;
	const event = new MouseEvent('click', { bubbles: true, cancelable: true });
	// jsdom can't navigate, so cancel the click once the guard has had its turn.
	document.body.addEventListener('click', (e) => e.preventDefault(), { once: true });
	const prevented = vi.spyOn(event, 'preventDefault');
	document.querySelector('span')!.dispatchEvent(event);
	return Object.assign(event, { guarded: prevented.mock.calls.length === 2 });
}

it('opens external links in the browser', () => {
	expect(click('https://example.com/a?b=1')).toHaveProperty('guarded', true);
	expect(Browser.OpenURL).toHaveBeenCalledWith('https://example.com/a?b=1');
});

it('leaves links within the app alone', () => {
	expect(click('/albums/')).toHaveProperty('guarded', false);
	expect(Browser.OpenURL).not.toHaveBeenCalled();
});

it('blocks other schemes without opening them', () => {
	expect(click('file:///etc/passwd')).toHaveProperty('guarded', true);
	expect(Browser.OpenURL).not.toHaveBeenCalled();
});

it('never opens a second window', () => {
	expect(window.open('https://example.com/')).toBeNull();
	expect(Browser.OpenURL).toHaveBeenCalledWith('https://example.com/');
});
