import { error } from '@sveltejs/kit';
import { getErrorMessage } from '$lib/errors/runtime-error';
import { getRawIpcBindings } from '$lib/ipc';

// This isn't in the root layout because SvelteKit shows a blank page when that one fails to
// load. From here, a failure shows routes/+error.svelte.
export const load = async () => {
	try {
		return await getRawIpcBindings().GetInitialData();
	} catch (cause) {
		error(500, getErrorMessage(cause));
	}
};
