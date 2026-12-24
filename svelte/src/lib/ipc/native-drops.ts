import { Events } from '@wailsio/runtime';

type DroppedFile = { id: string; name: string };
type FilesDropped = { zone: string; files: DroppedFile[] };

async function readFile({ id, name }: DroppedFile): Promise<File> {
	const response = await fetch(`/dropped-files/${id}`);
	if (!response.ok) throw new Error(`Can't import ${name}: ${(await response.text()).trim()}`);
	const content = await response.blob();
	return new File([content], name, { type: response.headers.get('Content-Type') ?? '' });
}

// Listens for files dropped on the element whose data-file-drop-target is `zone`. Only
// Linux sends these; see internal/app/dropped.go. Returns a function that stops listening.
export function onNativeDrop(
	zone: string | null | undefined,
	handle: (readFiles: () => Promise<File[]>) => void
): () => void {
	return Events.On('files-dropped', ({ data }: { data: FilesDropped }) => {
		if (data.zone === zone) handle(() => Promise.all(data.files.map(readFile)));
	});
}
