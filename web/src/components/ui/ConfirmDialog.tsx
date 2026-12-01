import { useEffect, useId, useState, type ReactNode } from 'react'
import { TriangleAlert } from 'lucide-react'

import { Button, Checkbox } from './index'
import { CopyValueButton } from './CopyValueButton'

export interface ConfirmAction {
  id: string
  label: string
}

interface ConfirmDialogProps {
  open: boolean
  severity?: 'danger' | 'warning'
  title: string
  description?: ReactNode
  resources?: Array<{ namespace?: string; kind?: string; name: string; copyName?: boolean }>
  consequenceNote?: string
  confirmLabel?: string
  cancelLabel?: string
  pendingLabel?: string
  pending?: boolean
  /** Text the user must type before confirming. */
  confirmationText?: string
  ignoreConfirmationCase?: boolean
  acknowledgementLabel?: string
  onConfirm: () => void
  onCancel: () => void
}

/**
 * Destructive-action confirmation. The user must tick the explicit
 * acknowledgement (and optionally type a confirmation phrase) before the confirm
 * button enables — mirrors the backend `confirmed: true` contract.
 */
export function ConfirmDialog(props: ConfirmDialogProps) {
  if (!props.open) return null
  return <ConfirmDialogBody {...props} />
}

function ConfirmDialogBody({
  severity = 'danger',
  title,
  description,
  resources = [],
  consequenceNote,
  confirmLabel,
  cancelLabel = 'Cancel',
  pendingLabel = 'Working…',
  pending = false,
  confirmationText,
  ignoreConfirmationCase = false,
  acknowledgementLabel = 'I understand this action cannot be undone.',
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  const [acknowledged, setAcknowledged] = useState(false)
  const [typed, setTyped] = useState('')
  const confirmationId = useId()
  const caseHintId = `${confirmationId}-case-hint`

  useEffect(() => {
    function handleKeyDown(event: KeyboardEvent) {
      if (event.key === 'Escape') onCancel()
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [onCancel])

  const enteredText = typed.trim()
  const typingSatisfied = !confirmationText || (ignoreConfirmationCase
    ? enteredText.toLowerCase() === confirmationText.toLowerCase()
    : enteredText === confirmationText)
  const canConfirm = acknowledged && typingSatisfied && !pending
  const accent = severity === 'danger'
    ? { border: 'border-kp-red-border', bg: 'bg-kp-red-bg/40', text: 'text-kp-red', button: 'danger' as const }
    : { border: 'border-kp-yellow-border', bg: 'bg-kp-yellow-bg/40', text: 'text-kp-yellow', button: 'warning' as const }
  const defaultConfirm = severity === 'danger' ? 'Confirm' : 'Continue'

  return (
    <div className="fixed inset-0 z-[var(--z-confirm)] grid place-items-center p-4" role="presentation">
      <div className="absolute inset-0 bg-black/70 backdrop-blur-sm" aria-hidden="true" onMouseDown={(event) => { if (event.target === event.currentTarget) onCancel() }} />
      <div role="alertdialog" aria-modal="true" aria-labelledby="confirm-dialog-title" className={`relative flex max-h-[calc(100dvh-2rem)] w-full min-w-0 max-w-lg flex-col overflow-y-auto overscroll-contain rounded-xl border ${accent.border} bg-kp-surface-0 shadow-dialog`}>
        <div className="flex shrink-0 items-start gap-2.5 px-4 pt-4 pb-2">
          <TriangleAlert size={18} strokeWidth={1.8} className={`mt-0.5 shrink-0 ${accent.text}`} aria-hidden="true" />
          <h2 id="confirm-dialog-title" className="m-0 min-w-0 text-title wrap-anywhere text-kp-text">{title}</h2>
        </div>
        {resources.length > 0 ? (
          <div className="shrink-0 px-4 pb-2">
            <ul className="m-0 grid max-h-40 list-none gap-1 overflow-y-auto rounded-lg border border-kp-overlay-0 bg-kp-crust p-2.5">
              {resources.map((resource) => (
                <li key={`${resource.namespace ?? ''}/${resource.kind ?? ''}/${resource.name}`} className="flex items-start justify-between gap-2 text-content text-kp-subtext">
                  <span className="min-w-0 wrap-anywhere select-text">
                    {resource.kind ? `${resource.kind} ` : ''}
                    <span className={resource.copyName ? 'select-all' : undefined}>{resource.name}</span>
                    {resource.namespace ? <span className="text-kp-overlay-text"> · ns {resource.namespace}</span> : null}
                  </span>
                  {resource.copyName ? <CopyValueButton label="Copy name" value={resource.name} /> : null}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        {description ? (
          <div className="min-h-12 overflow-y-auto px-4 py-1 text-content leading-relaxed wrap-anywhere text-kp-subtext">
            {description}
          </div>
        ) : null}
        <div className="grid shrink-0 gap-2 border-t border-kp-overlay-0 px-4 pt-3 pb-4">
          {consequenceNote ? (
            <p className={`m-0 rounded-r-md border-l-2 ${accent.border} ${accent.bg} px-3 py-2 text-content text-kp-subtext`} role="note">
              {consequenceNote}
            </p>
          ) : null}
          {confirmationText ? (
            <div className="grid grid-cols-1 gap-1">
              <label htmlFor={confirmationId} className="text-column wrap-anywhere text-kp-overlay-text">Type <strong className="text-kp-subtext">{confirmationText}</strong> to confirm</label>
              <input
                id={confirmationId}
                aria-describedby={ignoreConfirmationCase ? caseHintId : undefined}
                type="text"
                name="confirmation-name"
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                className="h-8 min-w-0 rounded-md border border-kp-overlay-0 bg-kp-crust px-2.5 text-content text-kp-text focus:border-kp-mauve focus:outline-none focus-visible:ring-2 focus-visible:ring-kp-mauve"
                value={typed}
                onChange={(event) => setTyped(event.target.value)}
              />
              {ignoreConfirmationCase ? (
                <p id={caseHintId} className="m-0 text-column text-kp-overlay-text">Uppercase and lowercase both work.</p>
              ) : null}
            </div>
          ) : null}
          <Checkbox checked={acknowledged} onChange={(event) => setAcknowledged(event.target.checked)}>
            {acknowledgementLabel}
          </Checkbox>
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="secondary" onClick={onCancel} disabled={pending}>{cancelLabel}</Button>
            <Button variant={accent.button} disabled={!canConfirm} onClick={onConfirm}>
              {pending ? pendingLabel : confirmLabel ?? defaultConfirm}
            </Button>
          </div>
        </div>
      </div>
    </div>
  )
}
