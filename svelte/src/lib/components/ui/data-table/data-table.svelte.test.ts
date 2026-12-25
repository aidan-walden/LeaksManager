import { flushSync, mount, unmount } from 'svelte';
import { describe, expect, it } from 'vitest';
import DataTable from './data-table.svelte';
import {
	RenderComponentConfig,
	RenderSnippetConfig,
	renderComponent,
	renderSnippet
} from './render-helpers';

describe('data table helpers', () => {
	it('wraps renderable helpers in config objects', () => {
		const component = {} as import('svelte').Component<Record<string, never>>;
		const snippet = (() => undefined) as never;

		expect(renderComponent(component, {})).toBeInstanceOf(RenderComponentConfig);
		expect(renderSnippet(snippet, { id: 1 })).toBeInstanceOf(RenderSnippetConfig);
	});

	it('exports render helper constructors', () => {
		expect(RenderComponentConfig).toBeDefined();
		expect(RenderSnippetConfig).toBeDefined();
	});
});

it('keeps a row, and so its open dialog, with its entry when others arrive', async () => {
	const props = $state({
		columns: [{ accessorKey: 'name', header: 'Name' }],
		data: [{ id: 1, name: 'Mine' }],
		getRowId: (entry: unknown) => String((entry as { id: number }).id)
	});
	const mounted = mount(DataTable, { target: document.body, props });
	const row = () =>
		[...document.querySelectorAll('tbody tr')].find((tr) => tr.textContent?.includes('Mine'));
	const before = row();
	props.data = [{ id: 2, name: 'New' }, ...props.data];
	flushSync();
	expect(document.querySelectorAll('tbody tr')).toHaveLength(2);
	expect(row()).toBe(before);
	await unmount(mounted);
});
