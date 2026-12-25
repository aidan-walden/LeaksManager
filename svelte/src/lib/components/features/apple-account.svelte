<script lang="ts">
	import { onMount } from 'svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { runAsyncAction } from '$lib/errors/async-action';

	const { ipcActions } = getAppServicesContext();

	let step = $state<'loading' | 'signed-out' | 'password' | 'code' | 'signed-in'>('loading');
	let busy = $state(false);
	let username = $state('');
	let password = $state('');
	let code = $state('');
	let loginId: string | null = null;
	let closed = false;

	async function loadAccount() {
		const account = await runAsyncAction(() => ipcActions.getAppleAccount());
		username = account?.username ?? username;
		step = account?.username ? 'signed-in' : 'signed-out';
	}

	onMount(() => {
		void loadAccount();
		return () => {
			closed = true;
			forgetSignIn();
		};
	});

	// Go holds the password until the code arrives, so don't leave it waiting.
	function forgetSignIn() {
		const pending = loginId;
		loginId = null;
		if (pending) void runAsyncAction(() => ipcActions.cancelAppleSignIn(pending));
	}

	// A failed action already showed a toast, so it only has to stop here.
	async function run(action: () => Promise<void>) {
		busy = true;
		await runAsyncAction(action);
		busy = false;
	}

	const submit = (event: SubmitEvent) => {
		event.preventDefault();
		return run(async () => {
			if (step === 'password') {
				const secret = password;
				password = '';
				({ loginId } = await ipcActions.signInToApple(username.trim(), secret));
				if (closed) return forgetSignIn();
				if (loginId) {
					step = 'code';
					return;
				}
			} else if (loginId) {
				const submitted = code.trim();
				code = '';
				await ipcActions.submitAppleCode(loginId, submitted);
				loginId = null;
			}
			await loadAccount();
		});
	};

	function cancel() {
		forgetSignIn();
		password = code = '';
		step = 'signed-out';
	}

	const signOut = () =>
		run(async () => {
			await ipcActions.signOutOfApple();
			username = '';
			await loadAccount();
		});
</script>

<div class="ml-8 text-sm">
	{#if step === 'loading'}
		<p class="text-muted-foreground">Loading Apple account…</p>
	{:else if step === 'signed-in'}
		<div class="flex items-center justify-between gap-4">
			<p class="min-w-0 truncate">Signed in as {username}</p>
			<Button variant="outline" size="sm" onclick={signOut} disabled={busy}>Sign out</Button>
		</div>
	{:else if step === 'signed-out'}
		<div class="flex items-center justify-between gap-4">
			<p class="text-muted-foreground">Uploading needs an Apple Music subscription.</p>
			<Button variant="outline" size="sm" onclick={() => (step = 'password')}>Sign in</Button>
		</div>
	{:else}
		<form class="grid gap-3" onsubmit={submit}>
			{#if step === 'password'}
				<p class="text-muted-foreground">
					Your password goes only to Apple and isn't saved. Apple doesn't support this method and
					could restrict your account.
				</p>
				<div class="grid gap-2">
					<Label for="apple-id">Apple ID</Label>
					<Input id="apple-id" type="email" bind:value={username} required disabled={busy} />
				</div>
				<div class="grid gap-2">
					<Label for="apple-password">Password</Label>
					<Input
						id="apple-password"
						type="password"
						autocomplete="off"
						bind:value={password}
						required
						disabled={busy}
					/>
				</div>
			{:else}
				<div class="grid gap-2">
					<Label for="apple-code">Two-factor code from Apple</Label>
					<Input
						id="apple-code"
						inputmode="numeric"
						autocomplete="one-time-code"
						bind:value={code}
						required
						disabled={busy}
					/>
				</div>
			{/if}
			<div class="flex justify-end gap-2">
				<Button variant="outline" size="sm" onclick={cancel} disabled={busy}>Cancel</Button>
				<Button type="submit" size="sm" disabled={busy}>
					{busy ? 'Signing in…' : step === 'password' ? 'Sign in' : 'Continue'}
				</Button>
			</div>
		</form>
	{/if}
</div>
