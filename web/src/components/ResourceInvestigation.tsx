import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { csrfForGeneration } from '../actions/csrf'
import { runLocalInvestigation } from '../api/client'
import type { LocalInvestigationResult } from '../api/types'
import { InvestigationFindings } from './InvestigationFindings'
import { Button, ErrorBanner } from './ui'

export interface ResourceInvestigationProps {
	target: { kind: string; namespace: string; name: string }
	generation: string
}

// ResourceInvestigation runs the local Resource investigation: deterministic
// six-state findings scoped to the target's two-hop neighborhood, all from the
// cached index (no extra cluster read). It is an explicit local control; the
// CSRF token is fetched fresh bound to the generation immediately before the
// mutation so a stale token can never cross a context switch. The result clears
// when the target or selection generation changes.
export function ResourceInvestigation({ target, generation }: ResourceInvestigationProps) {
	const [result, setResult] = useState<LocalInvestigationResult | null>(null)
	const key = `${generation}|${target.kind}|${target.namespace}|${target.name}`
	const [prevKey, setPrevKey] = useState(key)
	if (key !== prevKey) {
		setPrevKey(key)
		setResult(null)
	}
	const investigate = useMutation({
		mutationFn: async () => {
			const csrfToken = await csrfForGeneration(generation)
			return runLocalInvestigation(target, csrfToken)
		},
		onSuccess: setResult,
	})
	const run = result?.run
	return (
		<section aria-label="Resource investigation" className="grid gap-3">
			<div className="flex flex-wrap items-center justify-between gap-2">
				<p className="m-0 text-content text-kp-overlay-text">Deterministic six-state findings scoped to this resource's neighborhood, from the cached index. No extra cluster read.</p>
				<Button onClick={() => investigate.mutate()} disabled={investigate.isPending || !generation}>
					{investigate.isPending ? 'Investigating…' : 'Investigate'}
				</Button>
			</div>
			{investigate.error ? <ErrorBanner title="Investigation unavailable">{(investigate.error as Error).message}</ErrorBanner> : null}
			{run ? <InvestigationFindings findings={run.findings ?? []} emptyTitle="No findings" emptyDescription="Nothing needs attention in this resource's neighborhood." /> : null}
		</section>
	)
}