import { expect, it } from 'vitest';
import { Trail } from './trail';

type Navigation = Parameters<Trail['follow']>[0];

function visit(trail: Trail, type: string, from: string | null, to: string, delta?: number) {
	const target = (href: string | null) => ({ url: href && new URL(href, 'http://app') });
	trail.follow({ type, from: target(from), to: target(to), delta } as unknown as Navigation);
}

it('knows how far back the last two pages are', () => {
	const trail = new Trail();
	visit(trail, 'goto', null, '/songs/');
	visit(trail, 'link', '/songs/', '/artists/');
	visit(trail, 'link', '/artists/', '/albums/?artist=1');
	visit(trail, 'link', '/albums/?artist=1', '/albums/?artist=1&album=2');
	expect(trail.stepsBackTo('/albums/?artist=1')).toBe(1);
	expect(trail.stepsBackTo('/artists')).toBe(2);
	expect(trail.stepsBackTo('/songs/')).toBe(0);
	expect(trail.stepsBackTo('/albums/')).toBe(0);
});

it('follows the user back and forward', () => {
	const trail = new Trail();
	visit(trail, 'link', '/artists/', '/albums/?artist=1');
	visit(trail, 'link', '/albums/?artist=1', '/albums/?artist=1'); // replaces the page
	visit(trail, 'link', '/albums/?artist=1', '/albums/?artist=1&album=2');
	visit(trail, 'popstate', '/albums/?artist=1&album=2', '/albums/?artist=1', -1);
	expect(trail.stepsBackTo('/artists/')).toBe(1);
	visit(trail, 'popstate', '/albums/?artist=1', '/albums/?artist=1&album=2', 1);
	expect(trail.stepsBackTo('/albums/?artist=1')).toBe(1);
	visit(trail, 'popstate', '/albums/?artist=1&album=2', '/artists/', -2);
	expect(trail.stepsBackTo('/artists/')).toBe(0);
});
