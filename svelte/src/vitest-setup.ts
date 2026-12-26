import { afterAll } from 'vitest';

// bits-ui restores the body's style 24 ms after a dialog closes. Without this, that can run after
// jsdom is gone, and fail a run in which all tests passed.
afterAll(() => new Promise((resolve) => setTimeout(resolve, 50)));
