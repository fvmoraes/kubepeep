import { useNavigate } from 'react-router'
import type { ImageVulnerabilityReport, Pod } from '../../api/types'

export interface PodVulnSummary {
	high: number
	critical: number
	scanned: boolean
}

// reportMatchesPod reports whether a trivy-operator report targets a Pod: same
// namespace, the Pod itself (kind Pod) or its immediate owner, and one of the
// Pod's containers.
export function reportMatchesPod(report: ImageVulnerabilityReport, pod: Pod): boolean {
	if (report.namespace !== pod.namespace) return false
	const resourceMatch = (report.resourceKind === 'Pod' && report.resourceName === pod.name)
		|| (pod.owner != null && report.resourceKind === pod.owner.kind && report.resourceName === pod.owner.name)
	if (!resourceMatch) return false
	const containerNames = new Set((pod.containers ?? []).map(container => container.name))
	return containerNames.size === 0 || containerNames.has(report.containerName)
}

// reportsForPod returns the reports matching a Pod (for the CVEs window filter).
export function reportsForPod(pod: Pod, reports: ImageVulnerabilityReport[]): ImageVulnerabilityReport[] {
	return reports.filter(report => reportMatchesPod(report, pod))
}

// podVulnerabilitySummary joins trivy-operator reports onto a Pod row. Only
// fixable HIGH/CRITICAL counts are summed (the backend already filters).
export function podVulnerabilitySummary(pod: Pod, reports: ImageVulnerabilityReport[]): PodVulnSummary {
	let high = 0
	let critical = 0
	let scanned = false
	for (const report of reports) {
		if (!reportMatchesPod(report, pod)) continue
		scanned = true
		high += report.high
		critical += report.critical
	}
	return { high, critical, scanned }
}

// VulnerabilityCounter is the Pods-list cell: fixable HIGH (orange) and CRITICAL
// (yellow) counts. Clicking opens the CVEs window in the Security section,
// filtered to this Pod. "—" means trivy-operator has not scanned the Pod (never
// conflated with zero vulnerabilities).
export function VulnerabilityCounter({ pod, summary }: { pod: Pod; summary: PodVulnSummary }) {
	const navigate = useNavigate()
	if (!summary.scanned) {
		return <span className="text-content text-kp-overlay-text" title="Not scanned by trivy-operator">—</span>
	}
	const target = `/security/cves?pod=${encodeURIComponent(`${pod.namespace}/${pod.name}`)}`
	return (
		<button
			type="button"
			onClick={() => navigate(target)}
			className="control inline-flex cursor-pointer flex-wrap items-center gap-x-1.5 gap-y-0.5 border border-transparent px-1.5 text-content focus-visible:outline-2 focus-visible:outline-kp-mauve"
			aria-label={`View CVEs for ${pod.namespace}/${pod.name}`}
			title="Open the CVEs verification window"
		>
			{summary.critical > 0 ? <span className="font-medium text-kp-yellow tabular-nums">{summary.critical} critical</span> : null}
			{summary.high > 0 ? <span className="font-medium text-kp-peach tabular-nums">{summary.high} high</span> : null}
			{summary.critical === 0 && summary.high === 0 ? <span className="text-kp-overlay-text tabular-nums">0</span> : null}
		</button>
	)
}
