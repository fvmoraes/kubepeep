import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'

import { APIError, analyzeAI, getAIPreview } from '../api/client'
import type { AIAnalysisResult } from '../api/types'
import { AI_POLICY_VERSION } from './aiSettingsConstants'
import { Badge, Button } from './ui'
import { ErrorBanner, WarningBanner } from './ui/Banner'

interface AIAnalysisPanelProps {
	runId: string
	csrfToken: string
	provider: string
	providerLabel: string
	local?: boolean
}

function message(error: unknown, fallback: string): string {
	return error instanceof APIError ? error.message : fallback
}

/**
 * AI Analysis (BETA) under explicit action. Opening the panel reads the local
 * alias-only preview (no provider call). "Send once to [provider]" performs a
 * single consent-bound send; "Keep local" cancels with zero egress. The result
 * separates local observations from AI inference, hypotheses and read-only
 * recommendations; AI output never replaces local results.
 */
export function AIAnalysisPanel({ runId, csrfToken, provider, providerLabel, local = false }: AIAnalysisPanelProps) {
	const [stage, setStage] = useState<'closed' | 'preview' | 'result'>('closed')
	const [result, setResult] = useState<AIAnalysisResult | null>(null)

	const preview = useQuery({
		queryKey: ['ai-preview', runId],
		queryFn: ({ signal }) => getAIPreview(runId, signal),
		enabled: stage === 'preview',
		staleTime: 0,
		retry: false,
	})

	const analyze = useMutation({
		mutationFn: () => analyzeAI(runId, {
			provider,
			policyVersion: AI_POLICY_VERSION,
			payloadSha256: preview.data?.sha256 ?? '',
			accepted: true,
		}, csrfToken),
		onSuccess: (value) => { setResult(value); setStage('result') },
	})

	function open() {
		setResult(null)
		analyze.reset()
		setStage('preview')
	}

	if (stage === 'closed') {
		return (
			<div>
				<Button variant="secondary" onClick={open} disabled={!csrfToken} disabledReason={!csrfToken ? 'Waiting for the local session.' : undefined}>
					AI Analysis (BETA)
				</Button>
			</div>
		)
	}

	if (stage === 'result' && result) {
		return (
			<section aria-labelledby="ai-result-title" className="grid gap-2.5 rounded-lg border border-kp-overlay-0 p-3">
				<div className="flex items-center gap-2">
					<h3 id="ai-result-title" className="m-0 text-heading text-kp-text">AI Analysis</h3>
					<Badge variant="accent">BETA</Badge>
					<Badge variant="unknown">confidence: {result.envelope.confidence || 'unknown'}</Badge>
				</div>
				<WarningBanner>AI can make mistakes. Local results are authoritative; recommendations are read-only verification checks, never mutations.</WarningBanner>
				<ResultList title="Observed locally" items={result.envelope.observed} />
				<ResultList title="AI inference" items={result.envelope.inference} />
				<ResultList title="Hypotheses" items={result.envelope.hypotheses} />
				<ResultList title="Recommendations (read-only checks)" items={result.envelope.recommendations} />
				<ResultList title="Limitations" items={result.envelope.limitations} />
				<p className="m-0 text-column text-kp-overlay-text">Usage: {result.promptTokens} prompt · {result.outputTokens} output tokens.</p>
				<div><Button variant="secondary" onClick={() => setStage('closed')}>Close</Button></div>
			</section>
		)
	}

	// Preview stage.
	return (
		<section aria-labelledby="ai-preview-title" className="grid gap-2.5 rounded-lg border border-kp-accent-border p-3">
			<div className="flex items-center gap-2">
				<h3 id="ai-preview-title" className="m-0 text-heading text-kp-text">Review before sending</h3>
				<Badge variant="accent">BETA</Badge>
			</div>
			{preview.isPending ? <p className="m-0 text-content text-kp-overlay-text" role="status">Building the alias-only preview…</p> : null}
			{preview.isError ? <ErrorBanner>{message(preview.error, 'The preview could not be built.')}</ErrorBanner> : null}
			{preview.data ? (
				<>
					<CategoryList title="What will be shared" items={preview.data.shared} />
					<CategoryList title="Not included" items={preview.data.notIncluded} />
					<div className="grid gap-1 text-content text-kp-subtext">
						<p className="m-0"><strong>Provider and region:</strong> {providerLabel}{local ? ' · local loopback only' : ''}</p>
						<p className="m-0"><strong>Maximum cost:</strong> ~{preview.data.estimatedTokens} tokens (estimated ceiling)</p>
						<p className="m-0"><strong>Retention and limitations:</strong> {local
							? 'Local inference: evidence stays on this machine. The local server process may retain data in memory; review your local logs. AI can make mistakes.'
							: 'The provider may retain data under its terms. Review the provider privacy terms and your organization policies. AI can make mistakes.'}</p>
					</div>
					{analyze.isError ? <ErrorBanner>{message(analyze.error, 'The AI provider request failed.')}</ErrorBanner> : null}
					<div className="flex flex-wrap gap-2">
						<Button variant="primary" onClick={() => analyze.mutate()} disabled={analyze.isPending || !csrfToken}>
							{analyze.isPending ? 'Sending…' : `Send once to ${providerLabel}`}
						</Button>
						<Button variant="secondary" onClick={() => setStage('closed')} disabled={analyze.isPending}>Keep local</Button>
					</div>
				</>
			) : null}
		</section>
	)
}

function CategoryList({ title, items }: { title: string; items: string[] }) {
	return (
		<div className="grid gap-1">
			<h4 className="m-0 text-column uppercase tracking-wider text-kp-overlay-text">{title}</h4>
			<ul className="m-0 grid list-disc gap-0.5 pl-5 text-content text-kp-subtext">
				{items.map((item) => <li key={item}>{item}</li>)}
			</ul>
		</div>
	)
}

function ResultList({ title, items }: { title: string; items: string[] }) {
	if (items.length === 0) return null
	return (
		<div className="grid gap-1">
			<h4 className="m-0 text-column uppercase tracking-wider text-kp-overlay-text">{title}</h4>
			<ul className="m-0 grid list-disc gap-0.5 pl-5 text-content text-kp-subtext">
				{items.map((item, index) => <li key={`${item}-${index}`}>{item}</li>)}
			</ul>
		</div>
	)
}
