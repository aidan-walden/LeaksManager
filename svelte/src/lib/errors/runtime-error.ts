import { toast } from 'svelte-sonner';

export function getErrorMessage(error: unknown): string {
	if (error instanceof Error && error.message.trim().length > 0) {
		return error.message;
	}
	if (typeof error === 'string' && error.trim().length > 0) {
		return error;
	}
	if (error && typeof error === 'object') {
		try {
			return JSON.stringify(error);
		} catch {
			return 'Unknown runtime error';
		}
	}

	return 'Unknown runtime error';
}

export class RuntimeErrorNotifier {
	#shown = new WeakSet<object>();

	// Shows an error once, however many times the same object is reported: a failed action
	// reports its error and rethrows it, so it can come back as an unhandled rejection.
	notify(error: unknown, context?: string): void {
		if (typeof error === 'object' && error !== null) {
			if (this.#shown.has(error)) return;
			this.#shown.add(error);
		}

		const message = getErrorMessage(error);
		const toastMessage = context ? `${context}: ${message}` : message;

		if (typeof window !== 'undefined') {
			toast.error(toastMessage);
		}
	}
}
