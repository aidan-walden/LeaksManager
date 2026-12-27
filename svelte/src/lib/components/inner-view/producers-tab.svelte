<script lang="ts">
	import { Button } from '$lib/components/ui/button/index.js';
	import CreateProducerCard from '$lib/components/features/create-producer-card.svelte';
	import EmptyText from '$lib/components/shared/empty-text.svelte';
	import EntityActionsMenu from '$lib/components/shared/entity-actions-menu.svelte';
	import EntityCard from '$lib/components/shared/entity-card.svelte';
	import { invalidateAll } from '$app/navigation';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { albumsHref } from '$lib/features/library/library-view';
	import type { Artist, ProducerWithAliases } from '$lib/ipc';

	let {
		producers,
		artists
	}: {
		producers: ProducerWithAliases[];
		artists: Artist[];
	} = $props();

	let dialogOpen = $state(false);
	let currentProducer = $state<ProducerWithAliases | null>(null);
	const { ipcActions } = getAppServicesContext();

	function openCreateModal() {
		currentProducer = null;
		dialogOpen = true;
	}

	function onClickEdit(producer: ProducerWithAliases) {
		currentProducer = producer;
		dialogOpen = true;
	}

	async function onDelete(id: number) {
		await ipcActions.deleteProducer(id);
		await invalidateAll();
	}
</script>

<div class="items-left flex flex-row gap-4">
	<Button onclick={openCreateModal} aria-label="Create producer">+</Button>
</div>

{#if dialogOpen}
	<CreateProducerCard bind:open={dialogOpen} producer={currentProducer} {artists} />
{/if}

<div class="mt-4 flex flex-row flex-wrap gap-4">
	{#each producers as producer (producer.id)}
		<EntityCard name={producer.name} href={albumsHref({ type: 'producer', id: producer.id })}>
			{#if producer.aliases.length > 0}
				<div class="text-xs text-muted-foreground">
					<p class="font-semibold">Aliases</p>
					<ul class="mt-1 space-y-1">
						{#each producer.aliases as alias (alias.id)}
							<li class="break-words">{alias.alias}</li>
						{/each}
					</ul>
				</div>
			{:else}
				<p class="text-xs text-muted-foreground italic">No aliases</p>
			{/if}
			{#snippet menu()}
				<EntityActionsMenu
					name={producer.name}
					onEdit={() => onClickEdit(producer)}
					onDelete={() => onDelete(producer.id)}
				/>
			{/snippet}
		</EntityCard>
	{:else}
		<div class="flex-1"><EmptyText>No producers yet.</EmptyText></div>
	{/each}
</div>
