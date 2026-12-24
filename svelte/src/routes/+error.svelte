<script lang="ts">
	import { page } from '$app/state';
	import { Button } from '$lib/components/ui/button/index.js';
</script>

<main class="flex h-screen flex-col items-center justify-center gap-4 p-8 text-center">
	<h1 class="text-xl font-semibold">Something went wrong</h1>
	<p class="max-w-xl break-words text-muted-foreground">{page.error?.message}</p>
	<Button onclick={() => location.reload()}>Try again</Button>
</main>
