<script lang="ts">
	import { onMount } from 'svelte';
	import PauseIcon from '@lucide/svelte/icons/pause';
	import PlayIcon from '@lucide/svelte/icons/play';
	import { Button } from '$lib/components/ui/button/index.js';
	import { formatTime } from '$lib/features/upgrades/format';
	import { toAssetUrl } from '$lib/utils';

	let {
		yours,
		theirs,
		offset
	}: {
		yours: string;
		theirs: string;
		// How many seconds into the new file the user's one starts.
		offset: number;
	} = $props();

	type Side = 'yours' | 'theirs';

	let side = $state<Side>('theirs');
	let playing = $state(false);
	let time = $state(0);
	let durations = $state<Record<Side, number>>({ yours: 0, theirs: 0 });
	let problems = $state<Partial<Record<Side, boolean>>>({});
	let urls = $state.raw<Partial<Record<Side, string>>>({});
	const players: Partial<Record<Side, HTMLAudioElement>> = $state({});

	const names: Record<Side, string> = { yours: 'Yours', theirs: 'New' };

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

	// Goes on in the other file, at the same moment of the song.
	function switchTo(next: Side) {
		if (next === side) return;
		const [from, to] = [players[side], players[next]];
		const wasPlaying = playing;
		const target = (from?.currentTime ?? 0) + (next === 'theirs' ? offset : -offset);
		from?.pause();
		side = next;
		seek(target);
		if (wasPlaying) void to?.play().catch(() => (problems[next] = true));
	}

	function seek(seconds: number) {
		const player = players[side];
		if (!player) return;
		time = Math.min(Math.max(seconds, 0), durations[side] || 0);
		player.currentTime = time;
	}
</script>

<div class="flex items-center gap-3 rounded bg-muted p-3 sm:ml-7">
	{#each ['yours', 'theirs'] as const as name (name)}
		<audio
			bind:this={players[name]}
			src={urls[name]}
			preload="auto"
			onloadedmetadata={({ currentTarget }) => (durations[name] = currentTarget.duration)}
			ontimeupdate={({ currentTarget }) => name === side && (time = currentTarget.currentTime)}
			onplay={() => name === side && (playing = true)}
			onpause={() => name === side && (playing = false)}
			onerror={() => urls[name] && (problems[name] = true)}
		></audio>
	{/each}
	<Button
		size="icon"
		class="size-8"
		disabled={!urls[side] || problems[side]}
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
			step="0.1"
			value={time}
			aria-label="Position"
			aria-valuetext={formatTime(time)}
			oninput={({ currentTarget }) => seek(currentTarget.valueAsNumber)}
		/>
		<span class="w-24 text-right text-xs text-muted-foreground tabular-nums">
			{formatTime(time)} / {formatTime(durations[side])}
		</span>
	{/if}
</div>
