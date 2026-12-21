import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { cancelInvestigation, getAISettings, getInvestigationRun, startEnvironmentCollection } from '../api/client'
import type { DiagnosticRun, DiagnosticRunState } from '../api/types'
import { AIAnalysisPanel } from './AIAnalysisPanel'
import { AI_PROVIDERS } from './aiSettingsConstants'
import { InvestigationFindings } from './InvestigationFindings'
import { Button, ErrorBanner, InfoBanner } from './ui'

function isTerminal(state: DiagnosticRunState): boolean {
	return state === 'complete' || state === 'partial' || state === 'cancelled' || state === 'failed'
}

const stateLabel: Record<DiagnosticRunState, string> = {
	queued: 'Queued',
	collecting: 'Collecting',
	evaluating: 'Evaluating',
	complete: 'Complete',
	partial: 'Partial',
	cancelled: 'Cancelled',
	failed: 'Failed',
}

function progressText(run: DiagnosticRun): string {
	const { collected, pending, denied, domain } = run.progress
	const total = collected + pending
	const base = total > 0 ? `${collected} of ${total} checked` : 'Preparing collection…'
	const deniedPart = denied > 0 ? ` · ${denied} denied` : ''
	const domainPart = domain ? ` · ${domain}` : ''
	return `${base}${deniedPart}${domainPart}`
}

export interface EnvironmentCollectionProps {
	generation: string
	csrfToken: string
}

// EnvironmentCollection drives the async Environment investigation: start,
// bounded local polling by revision, and idempotent cancel. A context/generation
// change clears everything; a cancelled or partial run keeps only the local
// summary, which is never exportable. Progress is announced politely as a single
// status, never per object.
export function EnvironmentCollection({ generation, csrfToken }: EnvironmentCollectionProps) {
	const [runId, setRunId] = useState<string | null>(null)
	// Changing the selection generation clears the whole investigation. Adjust
	// state during render (not in an effect) to avoid cascading renders.
	const [prevGeneration, setPrevGeneration] = useState(generation)
	if (generation !== prevGeneration) {
		setPrevGeneration(generation)
		setRunId(null)
	}

	const start = useMutation({
		mutationFn: () => startEnvironmentCollection(csrfToken),
		onSuccess: run => setRunId(run.id),
	})
	const run = useQuery({
		queryKey: ['investigation-run', generation, runId],
		queryFn: ({ signal }) => getInvestigationRun(runId!, signal),
		enabled: runId !== null,
		refetchInterval: query => {
			const state = query.state.data?.state
			return state && !isTerminal(state) ? 1000 : false
		},
		retry: false,
	})
	const cancel = useMutation({
		mutationFn: () => cancelInvestigation(runId!, csrfToken),
		onSuccess: () => { void run.refetch() },
	})
	// AI Analysis (BETA) is offered only for a complete run when AI is enabled.
	// Partial/cancelled runs keep a non-exportable local summary and are never sent.
	const aiSettings = useQuery({ queryKey: ['ai-settings'], queryFn: ({ signal }) => getAISettings(signal), staleTime: 5_000, retry: false })
	const aiEnabled = aiSettings.data?.enabled ?? false
	const aiProvider = aiSettings.data?.consent?.provider ?? 'ollama'
	const aiOption = AI_PROVIDERS.find(option => option.id === aiProvider)

	const current = run.data
	const collecting = current !== undefined && !isTerminal(current.state)
	const busy = start.isPending || cancel.isPending
	const error = start.error ?? (run.error as Error | null)

	return (
		<section aria-label="Environment investigation" className="flex flex-col gap-3" onKeyDown={event => { if (event.key === 'Escape' && collecting) cancel.mutate() }}>
			<div className="flex flex-wrap items-center justify-between gap-2">
				<div className="flex flex-col gap-0.5">
					<h2 className="text-heading text-kp-text">Environment investigation</h2>
					<p className="text-content text-kp-overlay-text">Deterministic findings across the selected scope, from the cached index plus a bounded authorized collection.</p>
				</div>
				{runId === null ? (
					<Button variant="primary" onClick={() => start.mutate()} disabled={busy || !csrfToken} disabledReason={!csrfToken ? 'Waiting for the local session.' : undefined}>
						{start.isPending ? 'Starting…' : 'Start investigation'}
					</Button>
				) : (
					<Button variant="danger" onClick={() => cancel.mutate()} disabled={!collecting || busy}>
						{cancel.isPending ? 'Cancelling…' : 'Cancel investigation'}
					</Button>
				)}
			</div>

			{error ? <ErrorBanner title="Investigation unavailable">{error.message}</ErrorBanner> : null}

			{current ? (
				<>
					<div role="status" aria-live="polite" className="flex flex-wrap items-center gap-2 text-content text-kp-overlay-text">
						<span className="font-medium text-kp-text">{stateLabel[current.state]}</span>
						<span aria-hidden="true">·</span>
						<span>{progressText(current)}</span>
					</div>
					{current.partial || current.state === 'cancelled' ? (
						<InfoBanner title="Partial local summary">Only the already-validated local analysis is kept. It is not exportable.</InfoBanner>
					) : null}
					<InvestigationFindings findings={current.findings ?? []} emptyTitle={collecting ? 'Collecting evidence…' : 'No findings'} emptyDescription={collecting ? 'Findings appear as the collection progresses.' : 'Nothing needs attention in the analyzed scope.'} />
					{current.state === 'complete' && aiEnabled ? (
						<AIAnalysisPanel runId={current.id} csrfToken={csrfToken} provider={aiProvider} providerLabel={aiOption?.label ?? aiProvider} local={aiOption?.local} />
					) : null}
				</>
			) : null}
		</section>
	)
}