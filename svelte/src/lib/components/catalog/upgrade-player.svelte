<script lang="ts">
	import { onMount } from 'svelte';
	import PauseIcon from '@lucide/svelte/icons/pause';
	import PlayIcon from '@lucide/svelte/icons/play';
	import { Button } from '$lib/components/ui/button/index.js';
	import { formatTime } from '$lib/features/upgrades/format';
	import { toAssetUrl } from '$lib/utils';

	type Side = 'yours' | 'theirs';

	const LOAD_LIMIT = 6000;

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

	// How often a file was tried so far, and when to give up waiting for it.
	const tries: Record<Side, number> = { yours: 0, theirs: 0 };
	const timers: Partial<Record<Side, ReturnType<typeof setTimeout>>> = {};
	const looks: Partial<Record<Side, ReturnType<typeof setTimeout>>> = {};
	const abort = new AbortController();

	onMount(() => {
		tryToLoad('yours');
		tryToLoad('theirs');
		return () => {
			abort.abort();
			for (const name of ['yours', 'theirs'] as const) {
				clearTimeout(timers[name]);
				clearTimeout(looks[name]);
				if (urls[name]?.startsWith('blob:')) URL.revokeObjectURL(urls[name]);
			}
		};
	});

	// Plays from the file's own address, and only from a copy in memory if that fails twice:
	// WebKitGTK often refuses such a copy, but another system may refuse the address.
	function tryToLoad(name: Side) {
		if (abort.signal.aborted) return;
		clearTimeout(timers[name]);
		const url = toAssetUrl(name === 'yours' ? yours : theirs)!;
		const attempt = tries[name]++;
		if (attempt > 2) {
			problems[name] = true;
			return;
		}
		timers[name] = setTimeout(() => tryToLoad(name), LOAD_LIMIT);
		if (attempt === 0) urls = { ...urls, [name]: url };
		else if (attempt === 1) players[name]?.load();
		else void copyToMemory(name, url);
	}

	async function copyToMemory(name: Side, url: string) {
		try {
			const response = await fetch(url, { signal: abort.signal });
			if (!response.ok) throw new Error(response.statusText);
			const blob = await response.blob();
			if (!abort.signal.aborted && !problems[name]) {
				urls = { ...urls, [name]: URL.createObjectURL(blob) };
			}
		} catch {
			tryToLoad(name);
		}
	}

	function failed(name: Side) {
		if (durations[name]) problems[name] = true;
		else tryToLoad(name);
	}

	// WebKitGTK often says that a file is ready and 0 seconds long. It only finds out the real
	// length when it has to go to a position, and doesn't always tell, so this keeps looking.
	function measure(name: Side) {
		const player = players[name];
		if (!player || abort.signal.aborted || problems[name]) return;
		if (Number.isFinite(player.duration) && player.duration > 0) {
			clearTimeout(timers[name]);
			clearTimeout(looks[name]);
			loaded(name, player.duration);
		} else if (!durations[name] && player.duration === 0) {
			if (!player.seeking) player.currentTime = player.currentTime > 0.01 ? 0.01 : 0.02;
			clearTimeout(looks[name]);
			looks[name] = setTimeout(() => measure(name), 50);
		}
	}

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
			onloadedmetadata={() => measure(name)}
			ondurationchange={() => measure(name)}
			oncanplay={() => measure(name)}
			ontimeupdate={({ currentTarget }) =>
				name === side && !waiting && (time = currentTarget.currentTime)}
			onplay={() => name === side && (playing = true)}
			onpause={() => name === side && (playing = false)}
			onerror={() => urls[name] && failed(name)}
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
