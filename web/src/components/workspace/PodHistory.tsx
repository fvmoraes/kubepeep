import type { PodHistoryEntry } from '../../api/types'
import { dateTime } from '../resource/format'
import { eventBadgeVariant } from '../resource/status'
import { Badge } from '../ui'

const statusLabels: Record<string, string> = {
  PodCreated: 'Pod created',
  PodStarted: 'Pod started',
  PodTerminating: 'Pod terminating',
  PodDeleted: 'Pod deleted',
  PodSucceeded: 'Pod succeeded',
  PodFailed: 'Pod failed',
  ContainerTerminated: 'Container terminated',
}

export function PodHistory({ entries }: { entries: PodHistoryEntry[] }) {
  if (entries.length === 0) return null

  return <section className="grid gap-2" aria-label="Recorded Pod history">
    <h3 className="m-0 text-heading font-bold">Recorded Pod history</h3>
    <div className="overflow-x-auto rounded-lg border border-kp-overlay-0 bg-kp-surface-0">
      <table className="w-full border-collapse text-left text-content">
        <thead><tr className="border-b border-kp-overlay-0 text-column uppercase tracking-wider text-kp-overlay-text">
          {['Time', 'Resource', 'Event', 'Details'].map(column => <th key={column} scope="col" className="px-2.5 py-1.5 font-bold">{column}</th>)}
        </tr></thead>
        <tbody>{entries.map(entry => {
          const label = entry.kind === 'restart' ? 'Container restarted' : entry.kind === 'status' ? statusLabels[entry.reason ?? ''] ?? 'Status observed' : entry.reason || 'Kubernetes event'
          const reason = entry.kind !== 'event' && !(entry.reason && (statusLabels[entry.reason] || entry.reason === 'ContainerRestarted')) ? entry.reason : undefined
          const details = [entry.container, reason, entry.exitCode !== undefined ? `Exit code ${entry.exitCode}` : undefined, entry.kind === 'restart' ? `Restart count ${entry.count}` : entry.kind === 'event' && entry.count > 1 ? `${entry.count} occurrences` : undefined].filter(Boolean)
          return <tr key={`${entry.podUid}/${entry.id}`} className="border-b border-kp-overlay-0/50 last:border-0">
            <td className="px-2.5 py-1.5 whitespace-nowrap text-kp-subtext">{dateTime(entry.occurredAt)}</td>
            <td className="px-2.5 py-1.5 break-all text-kp-text" title={entry.podUid}>{entry.objectKind === 'Deployment' ? `Deployment ${entry.podName}` : entry.podName}</td>
            <td className="px-2.5 py-1.5 text-kp-text"><span className="inline-flex flex-wrap items-center gap-1.5">{entry.eventType ? <Badge variant={eventBadgeVariant(entry.eventType)}>{entry.eventType}</Badge> : null}{label}</span></td>
            <td className="px-2.5 py-1.5 break-words text-kp-subtext">
              {entry.message ? <p className="m-0">{entry.message}</p> : null}
              {details.length ? <p className="m-0">{details.join(' · ')}</p> : entry.message ? null : '—'}
            </td>
          </tr>
        })}</tbody>
      </table>
    </div>
  </section>
}
