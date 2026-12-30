import type { BadgeVariant } from '../../ui/Badge'
import type {
  BulkDeleteItemRequest, BulkDeleteOperation, BulkDeletePreview, BulkDeletePreviewItem, BulkDeleteResult, BulkDeleteStatus, DeleteProblem, DeleteRiskLevel,
} from '../../../api/types'

/** A row selected for deletion, independent of which table it came from. */
export interface DeleteRow {
  /** A registered collection ("pods") or "dynamic:group:version:resource:n|c". */
  collection: string
  namespace?: string
  name: string
  /** The identity the user selected, when the list carries it. */
  uid?: string
}

/** The word a reinforced delete requires. The server compares it exactly. */
export const reinforcedWord = 'DELETE'

export const standardAcknowledgement = 'I understand this action cannot be undone.'
export const reinforcedAcknowledgement = 'I understand the consequences of this action'

/** What the confirmation dialog asks of the user for a risk level. */
export function confirmationFor(level: DeleteRiskLevel): { acknowledgementLabel: string; confirmationText?: string } {
  return level === 2
    ? { acknowledgementLabel: reinforcedAcknowledgement, confirmationText: reinforcedWord }
    : { acknowledgementLabel: standardAcknowledgement }
}

const problemText: Record<DeleteProblem, string> = {
  NOT_FOUND: 'no longer exists',
  NOT_DELETABLE: 'the API server does not offer delete for it',
  NOT_IN_CATALOG: 'it is not in the cached API catalog yet. Sync the catalog',
  ALREADY_TERMINATING: 'it is already being deleted',
  REPLACED: 'it was replaced after you selected it',
}

export function problemLabel(problem: DeleteProblem): string { return problemText[problem] }

export const rowKey = (row: Pick<DeleteRow, 'collection' | 'namespace' | 'name'>) => `${row.collection}\u0000${row.namespace ?? ''}\u0000${row.name}`

/**
 * The objects that will be sent to the server: those with no problem. The
 * identity sent is the one selected in the list, so an object recreated after
 * the selection is refused by the server; the previewed identity is used only
 * when the list does not carry one.
 */
export function actionableItems(preview: BulkDeletePreview, rows: readonly DeleteRow[]): BulkDeleteItemRequest[] {
  const selected = new Map(rows.map(row => [rowKey(row), row]))
  const items: BulkDeleteItemRequest[] = []
  for (const item of preview.items) {
    if (item.problem) continue
    const row = selected.get(rowKey(item))
    items.push({ collection: item.collection, namespace: item.namespace || undefined, name: item.name, uid: row?.uid || item.uid })
  }
  return items
}

export function skippedItems(preview: BulkDeletePreview): BulkDeletePreviewItem[] {
  return preview.items.filter(item => item.problem)
}

/** "3 Pods", "1 Deployment", or "5 resources" when the kinds are mixed. */
export function countLabel(count: number, kinds: readonly string[]): string {
  if (kinds.length === 1) return `${count} ${kinds[0]}${count === 1 ? '' : 's'}`
  return `${count} resource${count === 1 ? '' : 's'}`
}

export interface StatusPresentation { label: string; variant: BadgeVariant }

const statuses: Record<BulkDeleteStatus, StatusPresentation> = {
  pending: { label: 'Waiting', variant: 'unknown' },
  deleting: { label: 'Deleting…', variant: 'info' },
  accepted: { label: 'Accepted', variant: 'healthy' },
  deleted: { label: 'Deleted', variant: 'healthy' },
  terminating: { label: 'Terminating', variant: 'warning' },
  recreated: { label: 'Deleted, replaced', variant: 'info' },
  already_terminating: { label: 'Already terminating', variant: 'warning' },
  not_found: { label: 'Already gone', variant: 'unknown' },
  conflict: { label: 'Replaced, not deleted', variant: 'danger' },
  forbidden: { label: 'Not permitted', variant: 'danger' },
  not_deletable: { label: 'Not deletable', variant: 'danger' },
  failed: { label: 'Failed', variant: 'danger' },
  canceled: { label: 'Canceled', variant: 'unknown' },
}

export function statusPresentation(status: BulkDeleteStatus): StatusPresentation { return statuses[status] }

/** Results that need the operator's attention, worst first. */
export function attention(results: readonly BulkDeleteResult[]): BulkDeleteResult[] {
  const order: BulkDeleteStatus[] = ['failed', 'forbidden', 'conflict', 'not_deletable', 'terminating', 'already_terminating', 'canceled', 'not_found']
  return results.filter(result => order.includes(result.status)).sort((left, right) => order.indexOf(left.status) - order.indexOf(right.status))
}

export type OutcomeTone = 'success' | 'warning' | 'error'

/** One honest sentence: nothing accepted is a failure, never a success. */
export function outcome(operation: BulkDeleteOperation): { tone: OutcomeTone; title: string; detail: string } {
  const { succeeded, failed, skipped, total } = operation
  const noun = (count: number) => `${count} object${count === 1 ? '' : 's'}`
  const parts = [succeeded > 0 ? `${succeeded} deleted` : '', failed > 0 ? `${failed} failed` : '', skipped > 0 ? `${skipped} skipped` : ''].filter(Boolean)
  const detail = parts.join(' · ') || 'Nothing was changed.'
  if (operation.state === 'canceled' && succeeded < total) return { tone: succeeded > 0 ? 'warning' : 'error', title: `Canceled after ${noun(succeeded)}`, detail }
  if (succeeded === 0) return { tone: 'error', title: failed > 0 ? 'Nothing was deleted' : 'Nothing to delete', detail }
  const terminating = operation.results.filter(result => result.status === 'terminating').length
  return {
    tone: failed > 0 || terminating > 0 ? 'warning' : 'success',
    title: `Deleted ${noun(succeeded)}`,
    detail: terminating > 0 ? `${detail} · ${terminating} waiting for finalizers` : detail,
  }
}

/** Selection state of the table the delete came from, for honest scope wording. */
export interface SelectionScope {
  /** Rows currently loaded in the table. */
  loaded: number
  /** More pages exist than are loaded. */
  hasMore: boolean
  /** Column filters narrow the loaded rows. */
  filtered?: boolean
}

/** Says exactly what a selection covers. It never covers rows that are not loaded. */
export function scopeText(scope: SelectionScope): string {
  const loaded = `${scope.loaded} loaded row${scope.loaded === 1 ? '' : 's'}`
  const base = scope.filtered ? `Selection covers only the ${loaded} that match the column filters.` : `Selection covers only the ${loaded}.`
  return scope.hasMore ? `${base} More results exist that are not loaded yet; load them to include them.` : base
}

type RowIdentity = { namespace?: string | null; name?: string; uid?: string; metadata?: { namespace?: string | null; name?: string; uid?: string } }

/**
 * Turns a list row into the object it stands for. `collection` is either a
 * fixed collection id or a function for tables that mix kinds. Rows without a
 * name cannot be deleted. Cluster-scoped objects have no namespace.
 */
export function deleteRowFor<T = unknown>(collection: string | ((row: T) => string | null)): (row: T) => DeleteRow | null {
  return row => {
    const id = typeof collection === 'function' ? collection(row) : collection
    const value = row as RowIdentity
    const source = value.metadata ?? value
    if (!id || !source.name) return null
    return { collection: id, namespace: source.namespace || undefined, name: source.name, uid: source.uid || undefined }
  }
}
