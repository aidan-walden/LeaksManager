/**
 * Returns the fields that differ from what the form opened with. A form saves only these,
 * because the sync from iCloud can change the others while it is open.
 */
export function changedFields<T extends object>(initial: T, current: T): Partial<T> {
	const changed: Partial<T> = {};
	for (const key of Object.keys(current) as (keyof T)[]) {
		if (JSON.stringify(current[key]) !== JSON.stringify(initial[key])) {
			changed[key] = current[key];
		}
	}
	return changed;
}
