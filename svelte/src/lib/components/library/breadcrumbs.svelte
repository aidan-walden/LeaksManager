<script lang="ts" module>
	export type Crumb = { label: string; href: string };
</script>

<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';

	let {
		parents,
		current,
		goBackTo
	}: {
		parents: Crumb[];
		current: string;
		// Goes back in the history if the page is there, and says whether it did.
		goBackTo: (href: string) => boolean;
	} = $props();

	function onclick(event: MouseEvent, href: string) {
		if (event.ctrlKey || event.metaKey || event.shiftKey) return;
		if (goBackTo(href)) event.preventDefault();
	}
</script>

<nav aria-label="Breadcrumb">
	<ol class="flex flex-wrap items-center gap-1 text-sm text-muted-foreground">
		{#each parents as { label, href } (href)}
			<li class="flex min-w-0 items-center gap-1">
				<a
					{href}
					class="rounded-sm break-words underline-offset-4 hover:text-foreground hover:underline"
					onclick={(event) => onclick(event, href)}>{label}</a
				>
				<ChevronRightIcon class="size-4 shrink-0" />
			</li>
		{/each}
		<li class="min-w-0 break-words text-foreground" aria-current="page">{current}</li>
	</ol>
</nav>
