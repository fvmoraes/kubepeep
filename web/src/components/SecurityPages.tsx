import { useQuery } from '@tanstack/react-query'
import { useSearchParams } from 'react-router'

import { getImageVulnerabilities, getPod, getStatus } from '../api/client'
import type { ImageVulnerabilityReport, ImageVulnerability } from '../api/types'
import { useGlobalNamespace } from '../context/GlobalNamespace'
import { reportsForPod } from './resource/imageVulnerabilities'
import { ResourcePage } from './resource/ResourcePage'
import { SelectionGate } from './resource/states'
import { StatePanel } from './StatePanel'
import { Badge } from './ui'
import { InfoBanner, WarningBanner } from './ui/Banner'

function useActiveSelection() {
	const status = useQuery({ queryKey: ['local-status'], queryFn: ({ signal }) => getStatus(signal), staleTime: 15_000 })
	return { status, selection: status.data?.selection ?? null }
}

function splitPodRef(value: string): { namespace: string; name: string } | null {
	const index = value.indexOf('/')
	if (index <= 0 || index === value.length - 1) return null
	return { namespace: value.slice(0, index), name: value.slice(index + 1) }
}

// Severity colors follow the product decision: HIGH = orange (peach),
// CRITICAL = yellow. Color is never the only signal — the label is always shown.
function SeverityBadge({ severity }: { severity: ImageVulnerability['severity'] }) {
	return severity === 'CRITICAL'
		? <Badge variant="warning" className="text-kp-yellow">CRITICAL</Badge>
		: <Badge variant="warning" className="text-kp-peach">HIGH</Badge>
}

function VulnerabilityTable({ vulnerabilities }: { vulnerabilities: ImageVulnerability[] }) {
	if (vulnerabilities.length === 0) {
		return <p className="m-0 text-content text-kp-overlay-text">No fixable HIGH/CRITICAL CVEs in this image.</p>
	}
	return (
		<div className="overflow-auto rounded-lg border border-kp-overlay-0">
			<table className="w-full text-left text-content">
				<thead className="bg-kp-surface-1 text-kp-overlay-text">
					<tr>
						<th className="p-2">Severity</th>
						<th className="p-2">CVE</th>
						<th className="p-2">Package</th>
						<th className="p-2">Installed</th>
						<th className="p-2">Fixed in</th>
						<th className="p-2">Reference</th>
					</tr>
				</thead>
				<tbody>
					{vulnerabilities.map((vuln, index) => (
						<tr key={`${vuln.id}-${index}`} className="border-t border-kp-overlay-0">
							<td className="p-2"><SeverityBadge severity={vuln.severity} /></td>
							<td className="p-2 font-mono text-kp-text">{vuln.id}</td>
							<td className="p-2 text-kp-subtext">{vuln.resource}</td>
							<td className="p-2 text-kp-subtext">{vuln.installedVersion || '—'}</td>
							<td className="p-2 text-kp-subtext">{vuln.fixedVersion}</td>
							<td className="p-2">{vuln.primaryLink ? <a className="text-kp-sky" href={vuln.primaryLink} target="_blank" rel="noreferrer noopener">advisory</a> : '—'}</td>
						</tr>
					))}
				</tbody>
			</table>
		</div>
	)
}

function ReportCard({ report }: { report: ImageVulnerabilityReport }) {
	return (
		<section className="grid gap-2 rounded-xl border border-kp-overlay-0 bg-kp-surface-0 p-4" aria-label={`Image ${report.image}`}>
			<header className="flex flex-wrap items-center justify-between gap-2">
				<div className="min-w-0">
					<h3 className="m-0 break-all text-heading text-kp-text">{report.image || 'unknown image'}</h3>
					<p className="m-0 text-content text-kp-overlay-text">
						{report.resourceKind}/{report.resourceName} · container {report.containerName} · ns {report.namespace}
					</p>
				</div>
				<div className="flex items-center gap-2">
					{report.critical > 0 ? <span className="text-content font-medium text-kp-yellow tabular-nums">{report.critical} critical</span> : null}
					{report.high > 0 ? <span className="text-content font-medium text-kp-peach tabular-nums">{report.high} high</span> : null}
				</div>
			</header>
			<VulnerabilityTable vulnerabilities={report.vulnerabilities} />
			{report.truncated ? <p className="m-0 text-content text-kp-yellow" role="note">CVE list truncated; counts reflect all fixable HIGH/CRITICAL findings.</p> : null}
		</section>
	)
}

// CVEsPage is the verification window in the Security section. It lists fixable
// HIGH/CRITICAL image CVEs from trivy-operator, optionally filtered to one Pod
// (via ?pod=namespace/name from the Pods list column). "Not collected" (no
// trivy-operator) is distinct from an authoritative zero.
export function CVEsPage() {
	const { status, selection } = useActiveSelection()
	const globalNamespace = useGlobalNamespace()
	const [params] = useSearchParams()
	const podParam = params.get('pod')
	const podRef = podParam ? splitPodRef(podParam) : null
	const generation = selection?.generation

	const vulnerabilities = useQuery({
		queryKey: ['image-vulnerabilities', generation, globalNamespace.value],
		queryFn: ({ signal }) => getImageVulnerabilities(signal),
		enabled: Boolean(selection),
		staleTime: 30_000,
		retry: false,
	})
	const pod = useQuery({
		queryKey: ['pod-for-cves', generation, podParam],
		queryFn: ({ signal }) => getPod(podRef!.namespace, podRef!.name, signal, generation),
		enabled: Boolean(selection && podRef),
		retry: false,
	})

	const result = vulnerabilities.data
	let reports: ImageVulnerabilityReport[] = result?.reports ?? []
	if (podRef && pod.data) reports = reportsForPod(pod.data.summary, reports)

	return (
		<ResourcePage title="CVEs" description="Fixable HIGH and CRITICAL image vulnerabilities reported by trivy-operator. Read-only; only CVEs with a published fix are shown.">
			<SelectionGate pending={status.isPending} error={status.error} selected={Boolean(selection)}>
				{podRef ? <InfoBanner>Filtered to Pod <strong>{podParam}</strong>. <a className="text-kp-sky" href="/security/cves">Clear filter</a></InfoBanner> : null}
				{vulnerabilities.isPending ? <StatePanel kind="loading" title="Reading image vulnerability reports">Querying trivy-operator VulnerabilityReports in the active scope.</StatePanel>
					: vulnerabilities.isError ? <StatePanel kind="error" title="Image vulnerability reports unavailable">The trivy-operator reports could not be read.</StatePanel>
					: result?.state === 'notCollected' ? <StatePanel kind="empty" title="trivy-operator not detected">No VulnerabilityReport CRD was found in the selected scope. Install the trivy-operator to scan workload images. Absence of scanning is not a clean bill of health.</StatePanel>
					: result?.state === 'denied' ? <WarningBanner>Access to trivy-operator vulnerability reports was denied for the active scope. Grant read access to vulnerabilityreports.aquasecurity.github.io to view CVEs.</WarningBanner>
					: podRef && pod.isPending ? <StatePanel kind="loading" title="Loading Pod">Resolving the Pod to filter its image reports.</StatePanel>
					: reports.length === 0 ? <StatePanel kind="empty" title="No fixable HIGH/CRITICAL CVEs">No fixable HIGH or CRITICAL image vulnerabilities were found{podRef ? ' for this Pod' : ' in the active scope'}.</StatePanel>
					: <div className="grid gap-3">{reports.map((report, index) => <ReportCard key={`${report.namespace}/${report.resourceName}/${report.containerName}/${index}`} report={report} />)}</div>}
				{result && result.deniedNamespaces.length > 0 && result.state === 'available' ? <WarningBanner>Some namespaces denied the read: {result.deniedNamespaces.join(', ')}. Their images are not covered.</WarningBanner> : null}
			</SelectionGate>
		</ResourcePage>
	)
}
