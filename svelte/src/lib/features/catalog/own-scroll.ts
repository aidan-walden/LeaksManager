// The space above and below the box, like the page's own padding.
const MARGIN = 16;
const MIN_HEIGHT = 200;

// Keeps the page still when a list inside of it reaches its end. A list without anything to
// scroll must not have `overscroll-behavior`: in Chromium, Page Down would do nothing in it.
export function containScroll(box: HTMLElement) {
	const observer = new ResizeObserver(() => {
		box.style.overscrollBehaviorY = box.scrollHeight > box.clientHeight ? 'contain' : '';
	});
	observer.observe(box);
	for (const child of box.children) observer.observe(child);
	return () => observer.disconnect();
}

// Makes a sticky box next to a longer list scroll by itself: a wheel over it never moves the
// page, even if everything fits into the box. The box ends where the window does, or its last
// rows could only be reached by scrolling the page.
export function ownScroll(box: HTMLElement) {
	let frame = 0;

	function fit() {
		frame = 0;
		const top = Math.max(box.getBoundingClientRect().top, MARGIN);
		box.style.height = `${Math.max(Math.floor(window.innerHeight - top - MARGIN), MIN_HEIGHT)}px`;
	}
	// Not at once, because a ResizeObserver reports an error if its callback resizes something.
	function fitSoon() {
		frame ||= requestAnimationFrame(fit);
	}
	function onWheel(event: WheelEvent) {
		if (event.ctrlKey || event.deltaY === 0) return; // zooming, or sideways
		const left = box.scrollHeight - box.clientHeight - box.scrollTop;
		// The position can be off by a fraction of a pixel.
		if (event.deltaY < 0 ? box.scrollTop <= 0 : left < 1) event.preventDefault();
	}

	fit();
	const release = containScroll(box);
	const observer = new ResizeObserver(fitSoon);
	observer.observe(document.body); // for what comes and goes above the box
	window.addEventListener('scroll', fitSoon, { passive: true });
	window.addEventListener('resize', fitSoon);
	box.addEventListener('wheel', onWheel, { passive: false });
	return () => {
		cancelAnimationFrame(frame);
		release();
		observer.disconnect();
		window.removeEventListener('scroll', fitSoon);
		window.removeEventListener('resize', fitSoon);
		box.removeEventListener('wheel', onWheel);
	};
}
