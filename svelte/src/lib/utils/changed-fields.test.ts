import { describe, expect, it } from 'vitest';
import { changedFields } from './changed-fields';

describe('changedFields', () => {
	const initial = { name: 'Song', artistIds: [1, 2], trackNumber: 3 };

	it('is empty when nothing changed', () => {
		expect(changedFields(initial, { ...initial, artistIds: [1, 2] })).toEqual({});
	});

	it('has only what changed, including cleared fields and another order', () => {
		expect(changedFields(initial, { name: 'Song', artistIds: [2, 1], trackNumber: 0 })).toEqual({
			artistIds: [2, 1],
			trackNumber: 0
		});
	});
});
