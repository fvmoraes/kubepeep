import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import type { DiagnosticFinding } from '../api/types'
import { InvestigationFindings } from './InvestigationFindings'

afterEach(cleanup)

function finding(overrides: Partial<DiagnosticFinding>): DiagnosticFinding {
	return {
		rule: 'W2',
		domain: 'Workload',
		subject: { kind: 'Deployment', namespace: 'portal', name: 'api', uid: 'uid-api' },
		code: 'ReplicasUnavailable',
		certainty: 'Confirmed',
		impact: 'Critical',
		...overrides,
	}
}

it('groups findings by domain in a stable order and labels each section', () => {
	render(<InvestigationFindings findings={[
		finding({ rule: 'C3', domain: 'Config', subject: { kind: 'ConfigMap', namespace: 'portal', name: 'unused' }, code: 'ConfigMapOrphan', certainty: 'Potential', impact: 'Info' }),
		finding({}),
		finding({ rule: 'S2', domain: 'Storage', subject: { kind: 'PersistentVolumeClaim', namespace: 'portal', name: 'data' }, code: 'PVCPending', certainty: 'Confirmed', impact: 'Warning' }),
	]} />)
	const sections = screen.getAllByRole('region').map(section => section.getAttribute('aria-label'))
	expect(sections).toEqual(['Workload findings', 'Storage findings', 'Config findings'])
})

it('renders all six certainty states with text labels, not color alone', () => {
	const states = ['Confirmed', 'Potential', 'Unknown', 'Incomplete', 'NotApplicable', 'PermissionDenied'] as const
	render(<InvestigationFindings findings={states.map((certainty, index) => finding({ rule: `R${index}`, certainty, subject: { kind: 'Pod', namespace: 'portal', name: `pod-${index}` } }))} />)
	expect(screen.getByText('Confirmed')).toBeInTheDocument()
	expect(screen.getByText('Potential')).toBeInTheDocument()
	expect(screen.getByText('Unknown')).toBeInTheDocument()
	expect(screen.getByText('Incomplete')).toBeInTheDocument()
	expect(screen.getByText('Not applicable')).toBeInTheDocument()
	expect(screen.getByText('Permission denied')).toBeInTheDocument()
})

it('shows subject identity, rule/code, impact, evidence, gaps and next check', () => {
	render(<InvestigationFindings findings={[finding({ evidence: ['AvailableBelowDesired'], gaps: ['WorkloadsIncomplete'], nextCheck: 'GetWorkload' })]} />)
	expect(screen.getByText('Deployment · portal/api')).toBeInTheDocument()
	expect(screen.getByText('W2')).toBeInTheDocument()
	expect(screen.getByText('ReplicasUnavailable')).toBeInTheDocument()
	expect(screen.getByText('Critical')).toBeInTheDocument()
	expect(screen.getByText('AvailableBelowDesired')).toBeInTheDocument()
	expect(screen.getByText('WorkloadsIncomplete')).toBeInTheDocument()
	expect(screen.getByText('GetWorkload')).toBeInTheDocument()
})

it('renders C1 inventory counts as a definition list', () => {
	render(<InvestigationFindings findings={[finding({
		rule: 'C1', domain: 'Config', subject: { kind: 'ConfigMap', namespace: 'portal', name: '' }, code: 'ConfigMapInventory',
		certainty: 'Incomplete', impact: 'Info', counts: { visible: 2, referenced: 3, resolved: 1, optional: 1, required: 2, unused: 1 },
	})]} />)
	const section = screen.getByRole('region', { name: 'Config findings' })
	expect(within(section).getByText('visible')).toBeInTheDocument()
	expect(within(section).getByText('referenced')).toBeInTheDocument()
	expect(within(section).getByText('unused')).toBeInTheDocument()
})

it('shows an empty state when there are no findings', () => {
	render(<InvestigationFindings findings={[]} emptyTitle="Nothing to investigate" />)
	expect(screen.getByText('Nothing to investigate')).toBeInTheDocument()
	expect(screen.queryAllByRole('region')).toHaveLength(0)
})

it('renders findings as list items within each domain section', () => {
	render(<InvestigationFindings findings={[finding({}), finding({ rule: 'W1', subject: { kind: 'Pod', namespace: 'portal', name: 'api-xyz' }, code: 'CrashLoopBackOff', certainty: 'Confirmed', impact: 'Warning' })]} />)
	const section = screen.getByRole('region', { name: 'Workload findings' })
	expect(within(section).getAllByRole('listitem')).toHaveLength(2)
})