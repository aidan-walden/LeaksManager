<script lang="ts">
	import type { Snippet } from 'svelte';

	let { children }: { children: Snippet } = $props();
</script>

<div
	class="flex flex-col items-center gap-3 rounded border p-8 text-center text-sm text-muted-foreground"
>
	{@render children()}
</div>
