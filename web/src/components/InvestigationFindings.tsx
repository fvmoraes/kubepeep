import type { DiagnosticCertainty, DiagnosticFinding, DiagnosticImpact } from '../api/types'
import { Badge, EmptyState, type BadgeVariant } from './ui'

// Certainty and impact map to the shared badge palette. Color is never the only
// signal: every badge carries its text label, so the six states stay readable
// without color and under screen readers.
const certaintyMeta: Record<DiagnosticCertainty, { label: string; variant: BadgeVariant }> = {
	Confirmed: { label: 'Confirmed', variant: 'danger' },
	Potential: { label: 'Potential', variant: 'warning' },
	Incomplete: { label: 'Incomplete', variant: 'info' },
	PermissionDenied: { label: 'Permission denied', variant: 'unknown' },
	Unknown: { label: 'Unknown', variant: 'unknown' },
	NotApplicable: { label: 'Not applicable', variant: 'default' },
}

const impactMeta: Record<DiagnosticImpact, { label: string; variant: BadgeVariant }> = {
	Critical: { label: 'Critical', variant: 'danger' },
	Warning: { label: 'Warning', variant: 'warning' },
	Info: { label: 'Info', variant: 'info' },
}

const domainOrder: Array<DiagnosticFinding['domain']> = ['Workload', 'Storage', 'Network', 'Config', 'Event', '']
const domainLabel: Record<DiagnosticFinding['domain'], string> = {
	Workload: 'Workload',
	Storage: 'Storage',
	Network: 'Network',
	Config: 'Config',
	Event: 'Events',
	'': 'Other',
}

export function CertaintyBadge({ certainty }: { certainty: DiagnosticCertainty }) {
	const meta = certaintyMeta[certainty] ?? certaintyMeta.Unknown
	return <Badge variant={meta.variant}>{meta.label}</Badge>
}

export function ImpactBadge({ impact }: { impact: DiagnosticImpact }) {
	const meta = impactMeta[impact] ?? impactMeta.Info
	return <Badge variant={meta.variant}>{meta.label}</Badge>
}

function subjectLabel(finding: DiagnosticFinding): string {
	const { kind, namespace, name } = finding.subject
	return namespace ? `${kind} · ${namespace}/${name}` : `${kind} · ${name}`
}

function findingKey(finding: DiagnosticFinding, index: number): string {
	const { kind, namespace, name, uid } = finding.subject
	return `${finding.rule}:${kind}:${namespace ?? ''}:${name}:${uid ?? ''}:${finding.code}:${index}`
}

// Counts are bounded inventory aggregates (C1). Render them as a compact
// definition list; the keys are structural, never free text.
function CountList({ counts }: { counts: Record<string, number> }) {
	const entries = Object.entries(counts)
	if (entries.length === 0) {
		return null
	}
	return (
		<dl className="flex flex-wrap gap-x-3 gap-y-1 text-caption text-kp-overlay-text">
			{entries.map(([key, value]) => (
				<div key={key} className="inline-flex items-baseline gap-1">
					<dt className="text-kp-subtext">{key}</dt>
					<dd className="font-medium text-kp-text tabular-nums">{value}</dd>
				</div>
			))}
		</dl>
	)
}

function TagList({ label, values }: { label: string; values?: string[] }) {
	if (!values || values.length === 0) {
		return null
	}
	return (
		<div className="flex flex-wrap items-center gap-1">
			<span className="text-caption text-kp-subtext">{label}</span>
			{values.map(value => (
				<span key={value} className="px-1.5 border border-kp-overlay-0 rounded bg-kp-surface-2 text-caption text-kp-overlay-text font-mono">
					{value}
				</span>
			))}
		</div>
	)
}

export interface InvestigationFindingsProps {
	findings: DiagnosticFinding[]
	className?: string
	emptyTitle?: string
	emptyDescription?: string
}

// InvestigationFindings presents the deterministic six-state findings grouped by
// domain. It is presentational: the same component serves the Resource and
// Environment views. Within a domain the engine's ordering is preserved.
export function InvestigationFindings({ findings, className = '', emptyTitle = 'No findings', emptyDescription = 'Nothing needs attention in the analyzed scope.' }: InvestigationFindingsProps) {
	if (findings.length === 0) {
		return <EmptyState title={emptyTitle} description={emptyDescription} className={className} />
	}
	const groups = domainOrder
		.map(domain => ({ domain, items: findings.filter(finding => finding.domain === domain) }))
		.filter(group => group.items.length > 0)
	return (
		<div className={`flex flex-col gap-5 ${className}`}>
			{groups.map(group => (
				<section key={group.domain || 'other'} aria-label={`${domainLabel[group.domain]} findings`}>
					<h3 className="flex items-center gap-2 text-heading text-kp-text mb-2">
						{domainLabel[group.domain]}
						<span className="text-caption text-kp-subtext font-normal tabular-nums">{group.items.length}</span>
					</h3>
					<ul className="flex flex-col gap-2">
						{group.items.map((finding, index) => (
							<li key={findingKey(finding, index)} className="border border-kp-overlay-0 rounded-lg bg-kp-surface-0 p-3 flex flex-col gap-2">
								<div className="flex flex-wrap items-center justify-between gap-2">
									<span className="text-content text-kp-text font-medium break-all">{subjectLabel(finding)}</span>
									<span className="flex items-center gap-1.5">
										<CertaintyBadge certainty={finding.certainty} />
										<ImpactBadge impact={finding.impact} />
									</span>
								</div>
								<div className="flex flex-wrap items-center gap-1.5 text-caption text-kp-subtext">
									<span className="font-mono text-kp-overlay-text">{finding.rule}</span>
									<span aria-hidden="true">·</span>
									<span className="font-mono text-kp-overlay-text">{finding.code}</span>
								</div>
								{finding.counts ? <CountList counts={finding.counts} /> : null}
								<TagList label="Evidence" values={finding.evidence} />
								<TagList label="Gaps" values={finding.gaps} />
								{finding.nextCheck ? (
									<span className="text-caption text-kp-subtext">
										Next check: <span className="font-mono text-kp-overlay-text">{finding.nextCheck}</span>
									</span>
								) : null}
							</li>
						))}
					</ul>
				</section>
			))}
		</div>
	)
}