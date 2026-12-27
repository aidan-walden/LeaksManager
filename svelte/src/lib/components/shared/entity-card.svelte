<script lang="ts">
	import type { Snippet } from 'svelte';
	import { AspectRatio } from '$lib/components/ui/aspect-ratio/index.js';

	// A card that opens `href` wherever it is clicked, except on its menu.
	let {
		name,
		href,
		image,
		menu,
		children
	}: {
		name: string;
		href: string;
		image?: string;
		menu: Snippet;
		children?: Snippet;
	} = $props();
</script>

<div class="relative mb-4 flex w-[256px] flex-col gap-2 rounded border p-4 hover:bg-accent/50">
	{#if image}
		<AspectRatio ratio={1 / 1} class="bg-muted">
			<img src={image} alt="" loading="lazy" class="size-full rounded-md object-cover" />
		</AspectRatio>
	{/if}
	<div class="flex flex-row justify-between gap-2">
		<div class="mt-2 flex min-w-0 flex-col gap-2">
			<!-- Not draggable, or the link could be dropped on an album as if it were a file. -->
			<a
				{href}
				draggable="false"
				class="block text-sm font-medium break-words outline-none after:absolute after:inset-0 after:rounded focus-visible:after:ring-2 focus-visible:after:ring-ring"
			>
				{name}
			</a>
			{@render children?.()}
		</div>
		<div class="relative z-10 shrink-0">{@render menu()}</div>
	</div>
</div>
