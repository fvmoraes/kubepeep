import { useEffect, useRef } from 'react'
import { CircleCheck, CircleX, LoaderCircle, TriangleAlert } from 'lucide-react'

import type { BulkDeleteOperation, BulkDeletePreview } from '../../../api/types'
import { Badge, Button } from '../../ui'
import { ConfirmDialog } from '../../ui/ConfirmDialog'
import { actionableItems, attention, confirmationFor, countLabel, outcome, problemLabel, scopeText, skippedItems, statusPresentation, type DeleteRow, type SelectionScope } from './plan'

/**
 * The confirmation shown before anything is deleted. It is the Pods dialog, with
 * the content the policy asks for: the objects, the cluster and context, the
 * namespaces, the impact, and, for critical or non-recreatable resources, the
 * reinforced confirmation. The Delete button stays disabled until it is met.
 */
export function BulkDeleteConfirm({ preview, rows, scope, pending, notice, error, onConfirm, onCancel }: {
  preview: BulkDeletePreview
  rows: readonly DeleteRow[]
  scope?: SelectionScope
  pending?: boolean
  notice?: string
  error?: string
  onConfirm: () => void
  onCancel: () => void
}) {
  const items = actionableItems(preview, rows)
  const actionableKeys = new Set(items.map(item => `${item.collection}\u0000${item.namespace ?? ''}\u0000${item.name}`))
  const targets = preview.items.filter(item => actionableKeys.has(`${item.collection}\u0000${item.namespace ?? ''}\u0000${item.name}`))
  const skipped = skippedItems(preview)
  const withFinalizers = targets.filter(item => item.finalizers.length > 0)
  const denied = targets.filter(item => item.permission === 'denied')
  const reinforced = preview.level === 2
  const kinds = [...new Set(targets.map(item => item.kind))].sort()
  const { acknowledgementLabel, confirmationText } = confirmationFor(preview.level)

  const description = (
    <div className="grid gap-2">
      <p className="m-0"><strong className="text-kp-text">Cluster</strong> {preview.cluster || '—'} · <strong className="text-kp-text">Context</strong> {preview.context}</p>
      {preview.namespaces.length > 0 ? <p className="m-0"><strong className="text-kp-text">Namespaces</strong> {preview.namespaces.join(', ')}</p> : <p className="m-0">Cluster-scoped: these objects do not belong to a namespace.</p>}
      {scope ? <p className="m-0 text-kp-overlay-text">{scopeText(scope)}</p> : null}
      {notice ? <p role="status" className="m-0 text-kp-yellow">{notice}</p> : null}
      {preview.warnings.length > 0 ? (
        <ul className="m-0 grid list-none gap-1 p-0" aria-label="Impact of this delete">
          {preview.warnings.map(warning => <li key={warning.code} className="flex gap-1.5"><TriangleAlert size={14} className="mt-0.5 shrink-0 text-kp-yellow" aria-hidden="true" /><span>{warning.message}</span></li>)}
        </ul>
      ) : null}
      {withFinalizers.length > 0 ? <p role="note" className="m-0 text-kp-yellow">{withFinalizers.length} selected object{withFinalizers.length === 1 ? ' has' : 's have'} finalizers. Deleting starts their cleanup and they may stay Terminating. KubePeep never removes finalizers.</p> : null}
      {denied.length > 0 ? <p role="note" className="m-0 text-kp-red">You do not appear to be allowed to delete {denied.length} of these. They will be reported as not permitted.</p> : null}
      {skipped.length > 0 ? (
        <details>
          <summary className="cursor-pointer text-kp-yellow">{skipped.length} selected object{skipped.length === 1 ? ' is' : 's are'} not included</summary>
          <ul className="m-0 mt-1 grid list-none gap-0.5 p-0">
            {skipped.map(item => <li key={`${item.collection}/${item.namespace}/${item.name}`}>{item.kind} {item.name}: {item.problem ? problemLabel(item.problem) : ''}</li>)}
          </ul>
        </details>
      ) : null}
      {error ? <p role="alert" className="m-0 text-kp-red">{error}</p> : null}
    </div>
  )

  return (
    <ConfirmDialog
      open
      severity="danger"
      title={`Delete ${countLabel(targets.length, kinds)}`}
      description={description}
      resources={targets.map(item => ({ kind: item.kind, namespace: item.namespace, name: item.name }))}
      consequenceNote={reinforced
        ? 'Reinforced confirmation. At least one object is critical, holds data, or is not known to be recreated by a controller. Nothing here is recreated for you, and a GitOps tool or operator is not a guarantee of recovery.'
        : 'Each object is owned by a running controller that recreates it. Local state inside it is lost. Each delete is authorized and checked against the selected identity before it runs.'}
      acknowledgementLabel={acknowledgementLabel}
      confirmationText={confirmationText}
      confirmLabel="Delete"
      cancelLabel="Cancel"
      pendingLabel="Deleting…"
      pending={pending}
      onConfirm={onConfirm}
      onCancel={onCancel}
    />
  )
}

/** Progress while the operation runs, then the result of every object. */
export function BulkDeleteProgress({ operation, summary, pollError, onCancel, onClose }: {
  operation: BulkDeleteOperation
  summary: string
  pollError?: string
  onCancel: () => void
  onClose: () => void
}) {
  const running = operation.state === 'running'
  const result = outcome(operation)
  const closeButton = useRef<HTMLButtonElement>(null)
  useEffect(() => { if (!running) closeButton.current?.focus() }, [running])
  useEffect(() => {
    if (running) return
    const keyboard = (event: KeyboardEvent) => { if (event.key === 'Escape') onClose() }
    document.addEventListener('keydown', keyboard)
    return () => document.removeEventListener('keydown', keyboard)
  }, [running, onClose])
  const needAttention = attention(operation.results)
  const percent = operation.total === 0 ? 100 : Math.round(operation.done / operation.total * 100)
  const Icon = running ? LoaderCircle : result.tone === 'error' ? CircleX : result.tone === 'warning' ? TriangleAlert : CircleCheck
  const tone = running ? 'text-kp-sky' : result.tone === 'error' ? 'text-kp-red' : result.tone === 'warning' ? 'text-kp-yellow' : 'text-kp-green'
  return (
    <div className="fixed inset-0 z-[var(--z-confirm)] grid place-items-center p-4" role="presentation">
      <div className="absolute inset-0 bg-black/70 backdrop-blur-sm" aria-hidden="true" />
      <div role="dialog" aria-modal="true" aria-labelledby="bulk-delete-title" className="relative flex max-h-[calc(100dvh-2rem)] w-full min-w-0 max-w-lg flex-col overflow-y-auto overscroll-contain rounded-xl border border-kp-overlay-1 bg-kp-surface-0 shadow-dialog">
        <div className="flex shrink-0 items-start gap-2.5 px-4 pt-4 pb-2">
          <Icon size={18} strokeWidth={1.8} className={`mt-0.5 shrink-0 ${tone} ${running ? 'animate-spin' : ''}`} aria-hidden="true" />
          <h2 id="bulk-delete-title" className="m-0 min-w-0 text-title wrap-anywhere text-kp-text">{running ? `Deleting ${summary}` : result.title}</h2>
        </div>
        <div className="grid gap-2 px-4 pb-2 text-content text-kp-subtext">
          <div role="progressbar" aria-label="Delete progress" aria-valuemin={0} aria-valuemax={operation.total} aria-valuenow={operation.done} className="h-1.5 w-full overflow-hidden rounded-full bg-kp-surface-3">
            <div className={`h-full ${running ? 'bg-kp-sky' : result.tone === 'error' ? 'bg-kp-red' : result.tone === 'warning' ? 'bg-kp-yellow' : 'bg-kp-green'}`} style={{ width: `${percent}%`, transition: 'width var(--motion-fast, 120ms) linear' }} />
          </div>
          <p role="status" aria-live="polite" className="m-0">{operation.done} of {operation.total} processed{running ? '' : ` · ${result.detail}`}</p>
          {pollError ? <p role="alert" className="m-0 text-kp-red">Progress could not be read: {pollError}. The delete keeps running on the server.</p> : null}
        </div>
        {!running && needAttention.length > 0 ? (
          <div className="px-4 pb-2">
            <ul className="m-0 grid max-h-52 list-none gap-1.5 overflow-y-auto rounded-lg border border-kp-overlay-0 bg-kp-crust p-2.5" aria-label="Objects that need attention">
              {needAttention.map(item => {
                const presentation = statusPresentation(item.status)
                return (
                  <li key={`${item.collection}/${item.namespace}/${item.name}`} className="grid gap-0.5 text-content text-kp-subtext">
                    <span className="flex flex-wrap items-center gap-1.5"><Badge variant={presentation.variant}>{presentation.label}</Badge><span className="wrap-anywhere text-kp-text">{item.kind} {item.name}</span>{item.namespace ? <span className="text-kp-overlay-text">· ns {item.namespace}</span> : null}</span>
                    {item.message ? <span className="text-kp-overlay-text">{item.message}</span> : null}
                    {item.finalizers?.length ? <span className="text-kp-overlay-text">Finalizers: {item.finalizers.join(', ')}</span> : null}
                  </li>
                )
              })}
            </ul>
          </div>
        ) : null}
        {!running ? (
          <details className="px-4 pb-2 text-content text-kp-subtext">
            <summary className="cursor-pointer">Result of every object ({operation.results.length})</summary>
            <ul className="m-0 mt-1 grid max-h-48 list-none gap-1 overflow-y-auto p-0">
              {operation.results.map(item => <li key={`${item.collection}/${item.namespace}/${item.name}`} className="flex flex-wrap items-center gap-1.5"><Badge variant={statusPresentation(item.status).variant}>{statusPresentation(item.status).label}</Badge><span className="wrap-anywhere">{item.kind} {item.name}{item.namespace ? ` · ns ${item.namespace}` : ''}</span></li>)}
            </ul>
          </details>
        ) : null}
        <div className="flex shrink-0 flex-wrap justify-end gap-2 border-t border-kp-overlay-0 px-4 pt-3 pb-4">
          {running ? <Button variant="secondary" onClick={onCancel}>Cancel remaining</Button> : <Button ref={closeButton} variant="secondary" onClick={onClose}>Close</Button>}
        </div>
      </div>
    </div>
  )
}
