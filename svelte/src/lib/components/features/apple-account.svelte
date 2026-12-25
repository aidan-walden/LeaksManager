<script lang="ts">
	import { onMount } from 'svelte';
	import { Button } from '$lib/components/ui/button/index.js';
	import { Input } from '$lib/components/ui/input/index.js';
	import { Label } from '$lib/components/ui/label/index.js';
	import { getAppServicesContext } from '$lib/contexts/app-services';
	import { runAsyncAction } from '$lib/errors/async-action';

	const { ipcActions } = getAppServicesContext();

	let step = $state<'loading' | 'signed-out' | 'password' | 'code' | 'key' | 'signed-in'>(
		'loading'
	);
	let busy = $state(false);
	let username = $state('');
	let password = $state('');
	let code = $state('');
	let keyProblem = $state<string | null>(null);
	let pin = $state('');
	let pinHint = $state<string | null>(null); // null if the key needs no PIN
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

	// Go holds the password until the second factor arrives, so don't leave it waiting.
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
				const signIn = await ipcActions.signInToApple(username.trim(), secret);
				loginId = signIn.loginId;
				if (closed) return forgetSignIn();
				if (loginId) {
					keyProblem = signIn.keyProblem;
					pinHint = null;
					step = signIn.securityKey ? 'key' : 'code';
					if (step === 'key') await askForKey(loginId);
					return;
				}
			} else if (step === 'key' && loginId) {
				return askForKey(loginId);
			} else if (loginId) {
				const submitted = code.trim();
				code = '';
				await ipcActions.submitAppleCode(loginId, submitted);
				loginId = null;
			}
			await loadAccount();
		});
	};

	// Resolves once the user touched the key, or if it needs something else first.
	async function askForKey(id: string) {
		const entered = pin;
		pin = '';
		const result = await ipcActions.useAppleSecurityKey(id, entered);
		// Canceling can come too late to stop the sign-in.
		if (loginId !== id) return result.done && !closed ? loadAccount() : undefined;
		if (result.done) {
			loginId = null;
			await loadAccount();
		} else if (result.wrongPin) {
			pinHint = result.pinTries ? `Wrong PIN. ${result.pinTries} tries left.` : 'Wrong PIN.';
		} else if (result.needsPin) {
			pinHint = 'This is the PIN of the key, not of your Apple account.';
		}
	}

	function cancel() {
		forgetSignIn();
		password = code = pin = '';
		step = 'signed-out';
	}

	const submitLabel = $derived.by(() => {
		if (busy) return step === 'key' ? 'Waiting for key…' : 'Signing in…';
		if (step === 'password') return 'Sign in';
		return step === 'key' && !pinHint ? 'Try again' : 'Continue';
	});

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
			{:else if step === 'key'}
				<p aria-live="polite">
					{#if busy}
						Insert your security key and touch it when it flashes.
					{:else if pinHint}
						Enter the PIN of your security key.
					{:else}
						Your Apple account needs your security key.
					{/if}
				</p>
				{#if pinHint}
					<div class="grid gap-2">
						<Label for="apple-key-pin">Security key PIN</Label>
						<Input
							id="apple-key-pin"
							type="password"
							autocomplete="off"
							minlength={4}
							bind:value={pin}
							required
							disabled={busy}
							aria-describedby="apple-key-pin-hint"
						/>
						<p id="apple-key-pin-hint" class="text-muted-foreground">{pinHint}</p>
					</div>
				{/if}
			{:else}
				{#if keyProblem}
					<p class="text-muted-foreground">
						Couldn't check whether your account uses a security key ({keyProblem}).
					</p>
				{/if}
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
				<Button variant="outline" size="sm" onclick={cancel} disabled={busy && step !== 'key'}>
					Cancel</Button
				>
				<Button type="submit" size="sm" disabled={busy}>
					{submitLabel}
				</Button>
			</div>
		</form>
	{/if}
</div>
