import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'

import {
	APIError,
	consentAIMemoryOnly,
	disableAISettings,
	enableAISettings,
	getAISettings,
	getSession,
	reconcileAIRemovals,
	removeAICredentials,
	storeAICredential,
} from '../api/client'
import type { AICredentialState } from '../api/types'
import { AI_POLICY_VERSION, AI_PROVIDERS } from './aiSettingsConstants'
import { Badge, Button, Card, CardContent, Checkbox, Input, Select } from './ui'
import { ErrorBanner, SuccessBanner, WarningBanner } from './ui/Banner'

function credentialLabel(state: AICredentialState): string {
	if (state === 'Configured') return 'Configured'
	if (state === 'SessionOnly') return 'Session only'
	return 'Unavailable'
}

function credentialVariant(state: AICredentialState): 'healthy' | 'warning' | 'unknown' {
	if (state === 'Configured') return 'healthy'
	if (state === 'SessionOnly') return 'warning'
	return 'unknown'
}

function message(error: unknown, fallback: string): string {
	return error instanceof APIError ? error.message : fallback
}

/**
 * Settings → Artificial Intelligence (BETA). Enablement requires an explicit
 * acceptance dialog (Cancel focused, Escape keeps AI off and restores focus).
 * Acceptance is not a send authorization. Credentials travel only to the local
 * core; the input is uncontrolled and cleared after submit, never held in React
 * state, never echoed. Remove Credentials works even disabled/offline.
 */
export function AISettingsCard() {
	const queryClient = useQueryClient()
	const session = useQuery({ queryKey: ['session'], queryFn: ({ signal }) => getSession(signal), staleTime: 5 * 60_000, retry: false })
	const status = useQuery({ queryKey: ['ai-settings'], queryFn: ({ signal }) => getAISettings(signal), staleTime: 5_000, retry: false })
	const csrfToken = session.data?.csrfToken ?? ''

	const [provider, setProvider] = useState('ollama')
	const [dialogOpen, setDialogOpen] = useState(false)
	const [memoryConsent, setMemoryConsent] = useState(false)
	const [notice, setNotice] = useState<string | null>(null)
	const keyRef = useRef<HTMLInputElement>(null)
	const enableRef = useRef<HTMLButtonElement>(null)
	const cancelRef = useRef<HTMLButtonElement>(null)

	const enabled = status.data?.enabled ?? false
	const consent = status.data?.consent ?? null
	const credentialState = status.data?.credentialState ?? 'Unavailable'
	const pendingRemovals = status.data?.pendingRemovals ?? 0
	const activeProvider = consent?.provider ?? provider
	const activeOption = AI_PROVIDERS.find((option) => option.id === activeProvider)
	const busy = !csrfToken || status.isPending

	const invalidate = () => queryClient.invalidateQueries({ queryKey: ['ai-settings'] })

	const enable = useMutation({
		mutationFn: () => enableAISettings(provider, AI_POLICY_VERSION, csrfToken),
		onSuccess: () => { setDialogOpen(false); setNotice(null); invalidate() },
	})
	const disable = useMutation({
		mutationFn: () => disableAISettings(csrfToken),
		onSuccess: () => { setNotice('AI disabled. Volatile credentials were cleared.'); invalidate() },
	})
	const store = useMutation({
		mutationFn: (secret: string) => storeAICredential(activeProvider, secret, csrfToken),
		onSuccess: (result) => {
			if (keyRef.current) keyRef.current.value = ''
			setNotice(result.state === 'SessionOnly' ? 'Credential kept in session memory only.' : 'Credential stored in the local vault.')
			invalidate()
		},
	})
	const remove = useMutation({
		mutationFn: () => removeAICredentials(activeProvider, csrfToken),
		onSuccess: (result) => {
			setNotice(result.removalPending ? 'Credential revoked locally. Vault removal is pending; reconcile when the vault is writable.' : 'Credential removed.')
			invalidate()
		},
	})
	const memory = useMutation({
		mutationFn: (accepted: boolean) => consentAIMemoryOnly(accepted, csrfToken),
		onSuccess: () => invalidate(),
	})
	const reconcile = useMutation({
		mutationFn: () => reconcileAIRemovals(csrfToken),
		onSuccess: (value) => { setNotice(value.pendingRemovals === 0 ? 'Pending removals reconciled.' : 'Some removals are still pending.'); invalidate() },
	})

	// Focus Cancel when the dialog opens; restore focus to the enable button on
	// close. Escape keeps AI off.
	useEffect(() => {
		if (dialogOpen) cancelRef.current?.focus()
	}, [dialogOpen])

	function closeDialog() {
		setDialogOpen(false)
		enableRef.current?.focus()
	}

	useEffect(() => {
		if (!dialogOpen) return
		function onKey(event: KeyboardEvent) {
			if (event.key === 'Escape') closeDialog()
		}
		document.addEventListener('keydown', onKey)
		return () => document.removeEventListener('keydown', onKey)
	}, [dialogOpen])

	function submitCredential() {
		const secret = keyRef.current?.value ?? ''
		if (secret === '') return
		store.mutate(secret)
	}

	const mutationError = enable.error ?? disable.error ?? store.error ?? remove.error ?? memory.error ?? reconcile.error

	return (
		<Card>
			<CardContent className="grid content-start gap-2.5 p-4">
				<div className="flex items-center gap-2">
					<h2 className="m-0 text-heading text-kp-text">Artificial Intelligence</h2>
					<Badge variant="accent">BETA</Badge>
				</div>

				{!enabled ? (
					<>
						<p className="m-0 text-content leading-relaxed text-kp-overlay-text">
							AI Investigation is off. No evidence leaves this machine and no provider is contacted. Enable it only after reviewing the provider terms and your organization's policies.
						</p>
						<label className="grid gap-1">
							<span className="text-column uppercase tracking-wider text-kp-overlay-text">Provider</span>
							<Select value={provider} onChange={(event) => setProvider(event.target.value)} disabled={busy}>
								{AI_PROVIDERS.map((option) => (
									<option key={option.id} value={option.id} disabled={!option.homologated}>
										{option.label}{option.homologated ? '' : ' (pending homologation)'}
									</option>
								))}
							</Select>
						</label>
						<div>
							<Button ref={enableRef} variant="primary" disabled={busy} disabledReason={busy ? 'Waiting for the local session.' : undefined} onClick={() => { setNotice(null); setDialogOpen(true) }}>
								Enable AI Investigation
							</Button>
						</div>
					</>
				) : (
					<>
						<p className="m-0 text-content text-kp-subtext">
							Enabled for <strong>{activeOption?.label ?? activeProvider}</strong> · policy {consent?.policyVersion}. Acceptance is not a send authorization; each send still needs its own consent.
						</p>
						<div className="flex flex-wrap items-center gap-2">
							<span className="text-column uppercase tracking-wider text-kp-overlay-text">Credential</span>
							<Badge variant={credentialVariant(credentialState)}>{credentialLabel(credentialState)}</Badge>
						</div>

						{activeOption?.local ? (
							<p className="m-0 rounded-md border border-kp-overlay-0 bg-kp-surface-1 px-3 py-2 text-content text-kp-subtext" role="note">
								Local inference · no API key. Evidence stays on this machine; the endpoint is loopback-only.
							</p>
						) : (
							<div className="grid gap-2 rounded-lg border border-kp-overlay-0 p-3">
								<label className="grid gap-1">
									<span className="text-column uppercase tracking-wider text-kp-overlay-text">API key</span>
									<Input ref={keyRef} type="password" autoComplete="off" autoCapitalize="off" spellCheck={false} placeholder={credentialState === 'Unavailable' ? 'Paste API key' : 'Replace API key'} disabled={busy} />
								</label>
								<div className="flex flex-wrap gap-2">
									<Button variant="primary" disabled={busy || store.isPending} onClick={submitCredential}>
										{credentialState === 'Unavailable' ? 'Store credential' : 'Replace credential'}
									</Button>
									<Button variant="danger" disabled={busy || remove.isPending} onClick={() => remove.mutate()}>
										Remove Credentials
									</Button>
								</div>
								{credentialState === 'Unavailable' ? (
									<div className="grid gap-1.5 border-t border-kp-overlay-0 pt-2">
										<Checkbox checked={memoryConsent} onChange={(event) => { setMemoryConsent(event.target.checked); memory.mutate(event.target.checked) }}>
											Keep the credential in session memory only (cleared on disable, idle or exit)
										</Checkbox>
										<p className="m-0 text-column text-kp-overlay-text">The native vault is unavailable. Without this consent AI stays off.</p>
									</div>
								) : null}
							</div>
						)}

						{pendingRemovals > 0 ? (
							<WarningBanner>
								{pendingRemovals} old credential removal(s) pending in the vault.{' '}
								<Button variant="secondary" disabled={busy || reconcile.isPending} onClick={() => reconcile.mutate()}>Reconcile</Button>
							</WarningBanner>
						) : null}

						<div>
							<Button variant="secondary" disabled={busy || disable.isPending} onClick={() => disable.mutate()}>
								Disable AI Investigation
							</Button>
						</div>
					</>
				)}

				{mutationError ? <ErrorBanner>{message(mutationError, 'The AI settings request failed.')}</ErrorBanner> : null}
				{notice ? <SuccessBanner>{notice}</SuccessBanner> : null}
			</CardContent>

			{dialogOpen ? (
				<div className="fixed inset-0 z-[var(--z-confirm)] grid place-items-center p-4" role="presentation">
					<div className="absolute inset-0 bg-black/70 backdrop-blur-sm" aria-hidden="true" onMouseDown={(event) => { if (event.target === event.currentTarget) closeDialog() }} />
					<div role="dialog" aria-modal="true" aria-labelledby="ai-enable-title" className="relative flex max-h-[calc(100dvh-2rem)] w-full min-w-0 max-w-lg flex-col overflow-y-auto rounded-xl border border-kp-accent-border bg-kp-surface-0 shadow-dialog">
						<div className="px-4 pt-4 pb-2">
							<h2 id="ai-enable-title" className="m-0 text-title text-kp-text">Enable AI Investigation (BETA)</h2>
						</div>
						<div className="overflow-y-auto px-4 py-1 text-content leading-relaxed text-kp-subtext">
							<p className="m-0">AI Investigation is in BETA. An external AI provider processes the evidence you approve. KubePeep minimizes and sanitizes that evidence, but sharing it can still expose patterns about your environment. The provider may retain data. AI can make mistakes. Review the provider's privacy terms and your organization's policies. You are responsible for deciding whether to connect this provider and share evidence. You can disable AI and remove credentials at any time.</p>
						</div>
						<div className="flex flex-wrap justify-end gap-2 border-t border-kp-overlay-0 px-4 pt-3 pb-4">
							<Button ref={cancelRef} variant="secondary" onClick={closeDialog} disabled={enable.isPending}>Cancel</Button>
							<Button variant="primary" onClick={() => enable.mutate()} disabled={enable.isPending || busy}>
								{enable.isPending ? 'Enabling…' : 'I understand and want to enable AI'}
							</Button>
						</div>
					</div>
				</div>
			) : null}
		</Card>
	)
}
