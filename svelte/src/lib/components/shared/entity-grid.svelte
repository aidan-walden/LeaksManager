<script lang="ts" generics="T extends { id: number; name: string }">
	import { Button } from '$lib/components/ui/button/index.js';
	import EmptyText from '$lib/components/shared/empty-text.svelte';
	import EntityActionsMenu from '$lib/components/shared/entity-actions-menu.svelte';
	import EntityCard from '$lib/components/shared/entity-card.svelte';
	import type { Component } from 'svelte';

	let {
		data,
		entityType,
		defaultThumbnail = '/images/default-album.png',
		createCardComponent: CreateCardComponent,
		resolveImage,
		resolveHref,
		onEdit,
		onDelete
	}: {
		data: T[];
		entityType: string;
		defaultThumbnail?: string;
		createCardComponent: Component<any>;
		resolveImage?: (entity: T) => string | null | undefined;
		resolveHref: (entity: T) => string;
		onEdit: (entity: T) => void;
		onDelete: (id: number) => void;
	} = $props();

	let creatingEntity = $state(false);

	function getEntityImage(entity: T): string {
		if (resolveImage) {
			return resolveImage(entity) ?? defaultThumbnail;
		}
		return defaultThumbnail;
	}
</script>

<div class="items-left flex flex-row gap-4">
	<Button onclick={() => (creatingEntity = true)} aria-label={`Create ${entityType}`}>+</Button>
</div>

{#if creatingEntity}
	<CreateCardComponent bind:open={creatingEntity} />
{/if}

<div class="mt-4 flex flex-row flex-wrap gap-4">
	{#each data as entity (entity.id)}
		<EntityCard name={entity.name} href={resolveHref(entity)} image={getEntityImage(entity)}>
			{#snippet menu()}
				<EntityActionsMenu
					label={`${entityType} Actions`}
					name={entity.name}
					onEdit={() => onEdit(entity)}
					onDelete={() => onDelete(entity.id)}
				/>
			{/snippet}
		</EntityCard>
	{:else}
		<div class="flex-1"><EmptyText>No {entityType}s yet.</EmptyText></div>
	{/each}
</div>
