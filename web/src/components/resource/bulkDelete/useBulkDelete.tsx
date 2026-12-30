import { useCallback, useEffect, useRef, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'

import { APIError, cancelBulkDelete, getBulkDelete, previewBulkDelete, startBulkDelete } from '../../../api/client'
import type { BulkDeleteOperation, BulkDeletePreview } from '../../../api/types'
import { csrfForGeneration } from '../../../actions/csrf'
import { useOptionalToast } from '../../ui/toastContext'
import { useSelectionBoundState } from '../useSelectionBoundState'
import { BulkDeleteConfirm, BulkDeleteProgress } from './BulkDeleteFlow'
import { actionableItems, countLabel, outcome, problemLabel, reinforcedWord, skippedItems, type DeleteRow, type SelectionScope } from './plan'

/** What identifies the environment a delete runs in. */
export interface BulkDeleteSelection {
  clusterProfileId: number
  context: string
  cluster: string
  generation: string
}

type Stage =
  | { kind: 'idle' }
  | { kind: 'previewing' }
  | { kind: 'confirm'; rows: DeleteRow[]; preview: BulkDeletePreview; scope?: SelectionScope; pending?: boolean; notice?: string; error?: string }
  | { kind: 'running'; rows: DeleteRow[]; preview: BulkDeletePreview; operationId: string; first: BulkDeleteOperation }

const idle: Stage = { kind: 'idle' }
const pollMs = 700
const invalidateEveryMs = 1_500

function failureMessage(error: unknown): string {
  if (error instanceof APIError) return error.message
  return error instanceof Error ? error.message : 'The request could not be completed.'
}

/**
 * The single delete flow every table uses: preview, confirmation at the level
 * the server decides, a background operation with progress, and per-object
 * results. The server enforces every rule; this only presents them.
 *
 * `start(rows)` begins the flow and `flow` is the element to render once. The
 * flow resets when the cluster, context or selection generation changes, and the
 * server cancels the operation in that case, so a delete never continues in
 * another environment.
 */
export function useBulkDelete(selection: BulkDeleteSelection | null | undefined, options: { onFinished?: (operation: BulkDeleteOperation) => void } = {}) {
  const queryClient = useQueryClient()
  // The result is also shown in the progress panel, so a toast is a courtesy.
  const toast = useOptionalToast()
  const generation = selection?.generation
  const [stage, setStage] = useSelectionBoundState<Stage>([selection?.clusterProfileId, selection?.context, selection?.cluster, generation], idle)
  const requests = useRef(new Set<AbortController>())
  const finished = useRef<string | null>(null)
  const lastInvalidation = useRef(0)
  const onFinished = useRef(options.onFinished)
  useEffect(() => { onFinished.current = options.onFinished })
  useEffect(() => () => {
    for (const controller of requests.current) controller.abort()
    requests.current.clear()
  }, [generation])

  const tracked = useCallback(async <T,>(operation: (signal: AbortSignal) => Promise<T>): Promise<T> => {
    const controller = new AbortController()
    requests.current.add(controller)
    try { return await operation(controller.signal) } finally { requests.current.delete(controller) }
  }, [])

  const runningId = stage.kind === 'running' ? stage.operationId : undefined
  const poll = useQuery({
    queryKey: ['bulk-delete', generation, runningId],
    queryFn: ({ signal }) => getBulkDelete(runningId!, signal),
    enabled: Boolean(runningId),
    refetchInterval: query => query.state.data && query.state.data.state !== 'running' ? false : pollMs,
    retry: false,
    gcTime: 0,
  })
  const operation = stage.kind === 'running' ? poll.data ?? stage.first : undefined
  const isDone = operation !== undefined && operation.state !== 'running'

  // Keep the list in step while the operation runs, without refetching on every poll.
  const progress = operation?.done
  useEffect(() => {
    if (progress === undefined || progress === 0) return
    const now = Date.now()
    if (now - lastInvalidation.current < invalidateEveryMs) return
    lastInvalidation.current = now
    void queryClient.invalidateQueries({ queryKey: ['resources'] })
  }, [progress, queryClient])

  // Final effects run once per operation: refresh the lists and tell the user.
  useEffect(() => {
    if (!operation || !isDone || finished.current === operation.id) return
    finished.current = operation.id
    void queryClient.invalidateQueries({ queryKey: ['resources'] })
    const summary = outcome(operation)
    if (summary.tone === 'success') toast?.success(summary.title, summary.detail)
    else if (summary.tone === 'warning') toast?.info(summary.title, summary.detail)
    else toast?.error(summary.title, summary.detail)
    onFinished.current?.(operation)
  }, [operation, isDone, queryClient, toast])

  const start = useCallback(async (rows: DeleteRow[], scope?: SelectionScope) => {
    if (!selection || stage.kind !== 'idle' || rows.length === 0) return
    setStage({ kind: 'previewing' })
    try {
      const preview = await tracked(async signal => previewBulkDelete(
        { expectedGeneration: selection.generation, target: { clusterProfileId: selection.clusterProfileId, context: selection.context }, items: rows.map(row => ({ collection: row.collection, namespace: row.namespace || undefined, name: row.name, uid: row.uid })) },
        await csrfForGeneration(selection.generation, signal), signal,
      ))
      if (actionableItems(preview, rows).length === 0) {
        const reasons = skippedItems(preview).slice(0, 3).map(item => `${item.name}: ${item.problem ? problemLabel(item.problem) : ''}`)
        toast?.error('Nothing can be deleted', reasons.join('; ') || 'None of the selected objects can be deleted.')
        setStage(idle)
        return
      }
      setStage({ kind: 'confirm', rows, preview, scope })
    } catch (error) {
      if (error instanceof DOMException && error.name === 'AbortError') return
      toast?.error('Could not check the selection', failureMessage(error))
      setStage(idle)
    }
  }, [selection, stage.kind, setStage, tracked, toast])

  const confirm = useCallback(async () => {
    if (!selection || stage.kind !== 'confirm' || stage.pending) return
    const { rows, preview, scope } = stage
    setStage({ ...stage, pending: true, error: undefined, notice: undefined })
    try {
      const first = await tracked(async signal => startBulkDelete({
        expectedGeneration: selection.generation, action: 'bulkDelete', confirmed: true,
        acknowledged: true, typedConfirmation: preview.level === 2 ? reinforcedWord : '',
        target: { clusterProfileId: selection.clusterProfileId, context: selection.context },
        items: actionableItems(preview, rows),
      }, await csrfForGeneration(selection.generation, signal), signal))
      finished.current = null
      setStage({ kind: 'running', rows, preview, operationId: first.id, first })
    } catch (error) {
      if (error instanceof DOMException && error.name === 'AbortError') return
      if (error instanceof APIError && error.code === 'CONFIRMATION_REQUIRED') {
        // The server decided this selection needs more than what was shown, for
        // example a controller disappeared. Show the new requirement.
        try {
          const fresh = await tracked(async signal => previewBulkDelete(
            { expectedGeneration: selection.generation, target: { clusterProfileId: selection.clusterProfileId, context: selection.context }, items: rows.map(row => ({ collection: row.collection, namespace: row.namespace || undefined, name: row.name, uid: row.uid })) },
            await csrfForGeneration(selection.generation, signal), signal,
          ))
          setStage({ kind: 'confirm', rows, preview: fresh, scope, notice: 'The confirmation this selection requires changed. Review it and confirm again.' })
          return
        } catch { /* fall through to the generic message */ }
      }
      setStage({ kind: 'confirm', rows, preview, scope, error: failureMessage(error) })
    }
  }, [selection, stage, setStage, tracked])

  const cancel = useCallback(async () => {
    if (!selection || stage.kind !== 'running') return
    try {
      await tracked(async signal => cancelBulkDelete(stage.operationId, await csrfForGeneration(selection.generation, signal), signal))
      void poll.refetch()
    } catch (error) {
      toast?.error('Could not cancel', failureMessage(error))
    }
  }, [selection, stage, tracked, poll, toast])

  const close = useCallback(() => {
    for (const controller of requests.current) controller.abort()
    requests.current.clear()
    setStage(idle)
  }, [setStage])

  let flow: ReactNode = null
  if (stage.kind === 'confirm') {
    flow = <BulkDeleteConfirm preview={stage.preview} rows={stage.rows} scope={stage.scope} pending={stage.pending} notice={stage.notice} error={stage.error} onConfirm={() => void confirm()} onCancel={close} />
  } else if (stage.kind === 'running' && operation) {
    flow = <BulkDeleteProgress operation={operation} summary={countLabel(operation.total, stage.preview.kinds)} pollError={poll.isError ? failureMessage(poll.error) : undefined} onCancel={() => void cancel()} onClose={close} />
  }
  return { start, busy: stage.kind !== 'idle', checking: stage.kind === 'previewing', flow }
}
