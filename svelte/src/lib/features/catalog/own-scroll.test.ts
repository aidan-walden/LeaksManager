import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ownScroll } from './own-scroll';

describe('ownScroll', () => {
	let box: HTMLElement;
	let stop: () => void;
	let resized: (() => void)[] = [];

	function layout({ top = 200, content = 1000, height = 400, scrollTop = 0 }) {
		box.getBoundingClientRect = () => ({ top }) as DOMRect;
		Object.defineProperties(box, {
			scrollHeight: { value: Math.max(content, height), configurable: true },
			clientHeight: { value: height, configurable: true },
			scrollTop: { value: scrollTop, configurable: true }
		});
	}
	function wheel(init: WheelEventInit) {
		const event = new WheelEvent('wheel', { cancelable: true, bubbles: true, ...init });
		box.dispatchEvent(event);
		return event.defaultPrevented ? 'stays' : 'scrolls';
	}

	beforeEach(() => {
		vi.stubGlobal(
			'ResizeObserver',
			class {
				constructor(callback: () => void) {
					resized.push(callback);
				}
				observe() {}
				disconnect() {}
			}
		);
		vi.stubGlobal('innerHeight', 700);
		box = document.body.appendChild(document.createElement('div'));
		layout({});
		stop = ownScroll(box);
	});
	afterEach(() => {
		stop();
		resized = [];
		box.remove();
		vi.unstubAllGlobals();
	});

	it('keeps the wheel from the page at both ends of a long list', () => {
		expect(wheel({ deltaY: -100 })).toBe('stays');
		expect(wheel({ deltaY: 100 })).toBe('scrolls');
		layout({ scrollTop: 300 });
		expect(wheel({ deltaY: -100 })).toBe('scrolls');
		expect(wheel({ deltaY: 100 })).toBe('scrolls');
		layout({ scrollTop: 599.5 });
		expect(wheel({ deltaY: 100 })).toBe('stays');
	});

	it('keeps the wheel from the page if there is nothing to scroll', () => {
		layout({ content: 100 });
		expect(wheel({ deltaY: 100 })).toBe('stays');
		expect(wheel({ deltaY: -100 })).toBe('stays');
	});

	// Chromium wouldn't let the keyboard scroll the page from there either.
	it('only sets overscroll-behavior while there is something to scroll', () => {
		resized.forEach((callback) => callback());
		expect(box.style.overscrollBehaviorY).toBe('contain');
		layout({ content: 100 });
		resized.forEach((callback) => callback());
		expect(box.style.overscrollBehaviorY).toBe('');
	});

	it('leaves zooming and scrolling sideways alone', () => {
		layout({ content: 100 });
		expect(wheel({ deltaY: 100, ctrlKey: true })).toBe('scrolls');
		expect(wheel({ deltaX: 100 })).toBe('scrolls');
	});

	it('ends where the window ends, also after the page scrolled', async () => {
		expect(box.style.height).toBe('484px');
		layout({ top: 16 });
		window.dispatchEvent(new Event('scroll'));
		await vi.waitFor(() => expect(box.style.height).toBe('668px'));
		layout({ top: 690 });
		window.dispatchEvent(new Event('resize'));
		await vi.waitFor(() => expect(box.style.height).toBe('200px'));
	});
});
