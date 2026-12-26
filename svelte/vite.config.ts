import tailwindcss from '@tailwindcss/vite';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig, searchForWorkspaceRoot } from 'vite';

export default defineConfig({
	plugins: [tailwindcss(), sveltekit()],
	server: {
		// Wails proxies to the dev server over IPv4 only, and `localhost` can mean ::1.
		host: '127.0.0.1',
		// The Taskfile points Wails at this port; strictPort fails loud instead of drifting
		// to 5174 and leaving the app on a stale or wrong server.
		port: 5173,
		strictPort: true,
		fs: {
			allow: [searchForWorkspaceRoot(process.cwd())]
		}
	},
	// Without this, tests get Svelte's server build, which can't mount components.
	resolve: process.env.VITEST ? { conditions: ['browser'] } : undefined,
	test: {
		environment: 'jsdom',
		globals: true,
		setupFiles: ['./src/vitest-setup.ts']
	}
});
