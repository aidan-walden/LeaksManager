import type { AfterNavigate } from '@sveltejs/kit';

// The pages before this one in the history. A link to where the user came from can then go back
// instead of forward, which keeps the scroll position there.
export class Trail {
	private pages: string[] = [];

	follow({ from, to, type, delta }: Pick<AfterNavigate, 'from' | 'to' | 'type' | 'delta'>) {
		// After the redirect at the start, `from` has no URL, whatever its type says.
		if (!from?.url || !to || from.url.href === to.url.href) return;
		if (type === 'popstate' && delta && delta < 0) {
			this.pages.splice(Math.max(this.pages.length + delta, 0));
		} else if (type !== 'enter') {
			this.pages.push(pageOf(from.url));
		}
	}

	// How many steps back the page is, or 0 if it isn't one of the last two.
	stepsBackTo(href: string): number {
		const page = pageOf(new URL(href, 'http://app'));
		return this.pages.slice(-2).reverse().indexOf(page) + 1;
	}
}

const pageOf = ({ pathname, search }: URL) => pathname.replace(/\/$/, '') + search;
