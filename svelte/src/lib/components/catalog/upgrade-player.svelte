<script lang="ts">
	import { onMount } from 'svelte';
	import PauseIcon from '@lucide/svelte/icons/pause';
	import PlayIcon from '@lucide/svelte/icons/play';
	import { Button } from '$lib/components/ui/button/index.js';
	import { formatTime } from '$lib/features/upgrades/format';
	import { toAssetUrl } from '$lib/utils';

	type Side = 'yours' | 'theirs';

	let {
		yours,
		theirs,
		offset,
		names = { yours: 'Yours', theirs: 'New' },
		class: className
	}: {
		yours: string;
		theirs: string;
		// How many seconds into the new file the user's one starts.
		offset: number;
		names?: Record<Side, string>;
		class?: string;
	} = $props();

	let side = $state<Side>('theirs');
	let playing = $state(false);
	let time = $state(0);
	let durations = $state<Record<Side, number>>({ yours: 0, theirs: 0 });
	let problems = $state<Partial<Record<Side, boolean>>>({});
	let urls = $state.raw<Partial<Record<Side, string>>>({});
	// Where to go on in the current file once it is loaded.
	let waiting = $state.raw<{ at: number; play: boolean } | null>(null);
	const players: Partial<Record<Side, HTMLAudioElement>> = $state({});

	// WebKitGTK can't play from Wails's own URL scheme, so the files are loaded first.
	onMount(() => {
		const abort = new AbortController();
		for (const [name, path] of [
			['yours', yours],
			['theirs', theirs]
		] as const) {
			fetch(toAssetUrl(path)!, { signal: abort.signal })
				.then((response) => {
					if (!response.ok) throw new Error(response.statusText);
					return response.blob();
				})
				.then((blob) => {
					if (!abort.signal.aborted) urls = { ...urls, [name]: URL.createObjectURL(blob) };
				})
				.catch(() => (problems[name] = !abort.signal.aborted));
		}
		return () => {
			abort.abort();
			for (const url of Object.values(urls)) URL.revokeObjectURL(url);
		};
	});

	function toggle() {
		const player = players[side];
		if (!player) return;
		if (playing) player.pause();
		else void player.play().catch(() => (problems[side] = true));
	}

	// Plays one of the files from a moment on its own clock.
	export function listen(to: Side, at: number) {
		if (to !== side) {
			players[side]?.pause();
			playing = false;
			side = to;
		}
		goTo(at, true);
	}

	// Goes on in the other file, at the same moment of the song.
	function switchTo(next: Side) {
		if (next === side) return;
		const from = players[side];
		const { at, play } = waiting ?? { at: from?.currentTime ?? 0, play: playing };
		from?.pause();
		playing = false;
		side = next;
		goTo(at + (next === 'theirs' ? offset : -offset), play);
	}

	function goTo(at: number, play: boolean) {
		const player = players[side];
		if (!player || !durations[side]) {
			waiting = { at, play };
			time = Math.max(at, 0);
			return;
		}
		waiting = null;
		seek(at);
		if (play) void player.play().catch(() => (problems[side] = true));
	}

	function seek(seconds: number) {
		const player = players[side];
		if (!player || !durations[side]) return;
		time = Math.min(Math.max(seconds, 0), durations[side]);
		player.currentTime = time;
	}

	function loaded(name: Side, duration: number) {
		durations[name] = duration;
		if (name === side && waiting) goTo(waiting.at, waiting.play);
	}
</script>

<div class={['flex items-center gap-3 rounded bg-muted p-3', className]}>
	{#each ['yours', 'theirs'] as const as name (name)}
		<audio
			bind:this={players[name]}
			src={urls[name]}
			preload="auto"
			onloadedmetadata={({ currentTarget }) => loaded(name, currentTarget.duration)}
			ontimeupdate={({ currentTarget }) =>
				name === side && !waiting && (time = currentTarget.currentTime)}
			onplay={() => name === side && (playing = true)}
			onpause={() => name === side && (playing = false)}
			onerror={() => urls[name] && (problems[name] = true)}
		></audio>
	{/each}
	<Button
		size="icon"
		class="size-8"
		disabled={!durations[side] || problems[side]}
		aria-label={playing ? 'Pause' : 'Play'}
		onclick={toggle}
	>
		{#if playing}<PauseIcon />{:else}<PlayIcon />{/if}
	</Button>
	<div class="flex rounded border bg-background p-0.5" role="group" aria-label="Version to hear">
		{#each ['yours', 'theirs'] as const as name (name)}
			<Button
				size="sm"
				class="h-7"
				variant={side === name ? 'default' : 'ghost'}
				aria-pressed={side === name}
				onclick={() => switchTo(name)}
			>
				{names[name]}
			</Button>
		{/each}
	</div>
	{#if problems[side]}
		<p class="flex-1 text-xs text-muted-foreground" role="alert">
			This system can't play this file.
		</p>
	{:else}
		<input
			type="range"
			class="flex-1 accent-primary"
			min="0"
			max={durations[side] || 1}
			disabled={!durations[side]}
			step="0.1"
			value={durations[side] ? time : 0}
			aria-label="Position"
			aria-valuetext={formatTime(time)}
			oninput={({ currentTarget }) => seek(currentTarget.valueAsNumber)}
		/>
		<span class="w-24 text-right text-xs text-muted-foreground tabular-nums">
			{durations[side] ? `${formatTime(time)} / ${formatTime(durations[side])}` : 'Loading…'}
		</span>
	{/if}
</div>
