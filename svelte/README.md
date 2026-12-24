# Renderer

The SvelteKit UI of the Wails desktop app. It is a single-page app (`ssr = false`) that calls the
Go backend through `src/lib/ipc`.

## Development

Run `pnpm dev:app` from the repo root. The UI needs the backend, so `pnpm dev` alone only shows a
page that can't load its data.

```sh
pnpm check
pnpm test:run
pnpm lint
```

## Structure

- `src/routes/` route entry points for the tabbed UI
- `src/lib/components/` shared UI and feature components
- `src/lib/contexts/` shared contexts
- `src/lib/ipc/` the calls into Go, and how files get there and back
- `src/lib/services/ipc-actions.svelte.ts` the same calls with error toasts, for components

`src/lib/ipc/generated/` comes from the Go service in `internal/app`. After changing a method
there, run `wails3 task generate:bindings` and commit the result.
