import { LoadingState } from './ui/LoadingState'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import {
  APIError,
  createNamespaceScope,
  deleteNamespaceScope,
  getNamespaceOptions,
  getNamespaceScopeOptions,
  getSession,
  getStatus,
  setDefaultNamespaceScope,
  selectNamespaceScope,
  updateNamespaceScope,
  validateNamespaceScope,
  type NamespaceScope,
  type NamespaceScopeMode,
  type NamespaceScopeValidation,
  type SelectionSummary,
} from '../api/client'
import { NamespaceInputError, parseNamespaceInput, validateNamespaceMode } from '../namespaces/namespaceInput'
import { StatePanel } from './StatePanel'
import { Badge, Button, Card, CardContent, CardHeader, Input, Select } from './ui'

interface NamespaceScopeFormProps {
  selection: SelectionSummary
  csrfToken: string | null
  /** Set when the local session could not be established; saving stays fail-closed. */
  sessionError?: string | null
  onSessionRetry?: () => void
  scope?: NamespaceScope | null
  suggestedName?: string
  firstScope?: boolean
  onSaved?: (scope: NamespaceScope) => void
  onCancel?: () => void
}

const emptyValidation: NamespaceScopeValidation = {
  valid: [],
  validCount: 0,
  duplicateCount: 0,
  discardedEmptyCount: 0,
  invalid: [],
  invalidCount: 0,
  existence: { checked: false, reasonCode: 'MODE_ALL' },
}

// Large batch pastes stay responsive: chips render up to this cap and the
// counters above always cover the whole input.
const maximumPreviewChips = 300
const namespacePickerPageSize = 100
// Auto existence check (F0): the backend tries to list namespaces whenever
// the identity permits it and reports checked/forbidden/unavailable — the
// client never assumes either way. Debounced to one request per pause.
const autoCheckDelayMs = 650

const scopeModes = [
  { value: 'all', label: 'All', description: 'Use all namespaces this identity can list.' },
  { value: 'list', label: 'List', description: 'Choose one or more namespaces.' },
] as const

function suggestScopeName(scopes: NamespaceScope[]): string {
  const usedNames = new Set(scopes.map((scope) => scope.name))
  let number = scopes.length + 1
  while (usedNames.has(`default-${number}`)) number += 1
  return number === 1 ? 'default' : `default-${number}`
}

function messageFor(error: Error): string {
  return error instanceof APIError ? error.message : 'The local API is offline.'
}

function isValidationReport(value: unknown): value is NamespaceScopeValidation {
  return Boolean(value) && typeof value === 'object' && Array.isArray((value as NamespaceScopeValidation).valid)
}

function existenceNote(existence: NamespaceScopeValidation['existence'], validCount: number, notFoundCount: number): { tone: 'info' | 'amber'; text: string } | null {
  if (!existence.checked) {
    if (existence.reasonCode === 'NAMESPACE_LIST_FORBIDDEN') {
      return { tone: 'amber', text: 'Namespace listing is denied for this identity. You can still save names you enter manually.' }
    }
    if (existence.reasonCode === 'NAMESPACE_LIST_UNAVAILABLE') {
      return { tone: 'amber', text: 'The cluster namespace list is unavailable. You can still save names you enter manually.' }
    }
    return null
  }
  return { tone: 'info', text: `Existence verified against the cluster: ${validCount} found${notFoundCount > 0 ? `, ${notFoundCount} not found` : ''}.` }
}

export function NamespaceScopeForm({ selection, csrfToken, sessionError, onSessionRetry, scope = null, suggestedName = 'default', firstScope = false, onSaved, onCancel }: NamespaceScopeFormProps) {
  const [name, setName] = useState<string | null>(scope?.name ?? null)
  const [mode, setMode] = useState<Exclude<NamespaceScopeMode, 'single'>>(scope?.mode === 'all' ? 'all' : 'list')
  const [rawInput, setRawInput] = useState(scope ? scope.namespaces.join('\n') : '')
  const [defaultNamespace, setDefaultNamespace] = useState(scope?.defaultNamespace ?? selection.defaultNamespace ?? '')
  const [serverValidation, setServerValidation] = useState<NamespaceScopeValidation | null>(null)
  const [autoCheckState, setAutoCheckState] = useState<'idle' | 'running' | 'error'>('idle')
  const [pickerFilter, setPickerFilter] = useState('')
  const [pickerLimit, setPickerLimit] = useState(namespacePickerPageSize)
  const [wizardStep, setWizardStep] = useState<'scope' | 'namespaces'>('scope')
  const [manualEntry, setManualEntry] = useState(false)
  const manualInput = useRef<HTMLTextAreaElement>(null)
  const wizardHeading = useRef<HTMLHeadingElement>(null)
  const focusWizardHeading = useRef(false)
  const editing = scope !== null
  const inFlightRef = useRef<AbortController | null>(null)
  const payloadRef = useRef('')

  const parsed = useMemo(() => {
    if (mode === 'all') {
      return { validation: emptyValidation, error: null }
    }
    try {
      return { validation: parseNamespaceInput(rawInput), error: null }
    } catch (error) {
      return {
        validation: emptyValidation,
        error: error instanceof NamespaceInputError ? error.message : 'The namespace input is invalid.',
      }
    }
  }, [mode, rawInput])

  // The server existence check is authoritative when it ran: names missing
  // from the cluster arrive as NAMESPACE_NOT_FOUND entries. Local parsing
  // remains the fallback while the request is in flight or was refused.
  const shownValidation = isValidationReport(serverValidation) ? serverValidation : parsed.validation

  const updateMode = (value: typeof mode) => {
    setMode(value)
    setServerValidation(null)
    setAutoCheckState('idle')
  }

  const updateRawInput = (value: string) => {
    setRawInput(value)
    setServerValidation(null)
    setAutoCheckState('idle')
  }

  const toggleItem = (item: string, remove: boolean) => {
    const entries = [...parsed.validation.valid, ...parsed.validation.invalid.map(({ input }) => input)]
    const updated = remove ? entries.filter((entry) => entry !== item) : [...entries, item]
    const structured = 'format' in parsed.validation && (parsed.validation.format === 'json' || parsed.validation.format === 'yaml')
    updateRawInput(structured ? JSON.stringify(updated) : updated.join('\n'))
  }
  const removeItem = (item: string) => toggleItem(item, true)

  const requestBody = () => ({
    clusterProfileId: selection.clusterProfileId,
    context: selection.context,
    expectedGeneration: selection.generation,
    name: effectiveName.trim(),
    mode,
    defaultNamespace: effectiveDefaultNamespace || null,
    ...(mode === 'all' ? {} : { rawInput }),
  })

  // Existence check payload intentionally excludes name/default selections so
  // typing a title never re-fires a cluster request.
  const checkPayload = useCallback(() => ({
    clusterProfileId: selection.clusterProfileId,
    context: selection.context,
    mode,
    ...(mode === 'all' ? {} : { rawInput }),
  }), [mode, rawInput, selection.clusterProfileId, selection.context])

  // F0/U12: when the identity may list namespaces, offer the real cluster
  // list for picking; otherwise the manual paste flow remains the primary
  // path. The client never assumes — the endpoint answers for itself.
  const clusterNamespaces = useQuery({
    queryKey: ['cluster-namespace-options', selection.generation],
    queryFn: ({ signal }) => getNamespaceOptions(signal, selection.generation),
    staleTime: 60_000,
    retry: false,
  })
  const clusterListDenied = clusterNamespaces.isError && (clusterNamespaces.error as APIError).status === 403
  const clusterNamespaceItems = useMemo(() => Array.isArray(clusterNamespaces.data) ? clusterNamespaces.data : [], [clusterNamespaces.data])
  const initialOptions = useMemo(() => clusterNamespaceItems.map(({ name }) => name), [clusterNamespaceItems])
  const namespaceChoices = mode === 'all' ? initialOptions : shownValidation.valid
  const effectiveDefaultNamespace = namespaceChoices.includes(defaultNamespace)
    ? defaultNamespace
    : mode === 'all' ? '' : (namespaceChoices[0] ?? '')
  const listedNamespaces = useMemo(() => {
    const filter = pickerFilter.trim().toLowerCase()
    return filter === '' ? clusterNamespaceItems : clusterNamespaceItems.filter((namespace) => namespace.name.includes(filter))
  }, [clusterNamespaceItems, pickerFilter])

  const validation = useMutation({
    mutationFn: () => validateNamespaceScope(checkPayload(), csrfToken!),
    onSuccess: (report) => {
      if (isValidationReport(report)) setServerValidation(report)
    },
  })
  const save = useMutation({
    mutationFn: () => editing
      ? updateNamespaceScope(scope.id, {
        ...requestBody(),
        version: scope.version,
      }, csrfToken!)
      : createNamespaceScope(requestBody(), csrfToken!),
    onSuccess: (savedScope) => {
      inFlightRef.current?.abort()
      payloadRef.current = ''
      setAutoCheckState('idle')
      if (!editing && !firstScope) {
        setName(null)
        setRawInput('')
        setDefaultNamespace('')
        setPickerFilter('')
        setPickerLimit(namespacePickerPageSize)
        setServerValidation(null)
        setMode('list')
      }
      validation.reset()
      onSaved?.(savedScope)
    },
  })

  // Automatic existence check (F0/V0-04): run shortly after every input pause
  // whenever a session exists. The backend lists namespaces when RBAC allows
  // and reports FORBIDDEN/UNAVAILABLE otherwise — the client never guesses.
  useEffect(() => {
    if (!csrfToken || mode === 'all' || parsed.error || parsed.validation.valid.length === 0) {
      return
    }
    const payload = checkPayload()
    payloadRef.current = JSON.stringify(payload)
    const timer = window.setTimeout(() => {
      inFlightRef.current?.abort()
      const controller = new AbortController()
      inFlightRef.current = controller
      setAutoCheckState('running')
      void (async () => {
        try {
          const report = await validateNamespaceScope(payload, csrfToken, controller.signal)
          if (controller.signal.aborted || payloadRef.current !== JSON.stringify(payload)) return
          if (isValidationReport(report)) {
            setServerValidation(report)
            setAutoCheckState('idle')
          }
        } catch (cause) {
          if (controller.signal.aborted || (cause as Error)?.name === 'AbortError') return
          setAutoCheckState('error')
        }
      })()
    }, autoCheckDelayMs)
    return () => {
      window.clearTimeout(timer)
      inFlightRef.current?.abort()
    }
  }, [checkPayload, csrfToken, mode, parsed.error, parsed.validation])

  const shownModeError = parsed.error ?? validateNamespaceMode(mode, shownValidation)
  const effectiveName = name ?? suggestedName
  const nameError = effectiveName.trim() === '' ? 'Enter a name for this scope.' : null
  const hasInput = name !== null || rawInput.trim() !== '' || mode === 'all'

  const canContactServer = csrfToken !== null && !validation.isPending && !save.isPending
  const canValidate = canContactServer && shownModeError === null && mode !== 'all' && parsed.validation.valid.length > 0
  // All mode resolves through the Kubernetes namespace list at every step, so
  // saving it for an identity that cannot list would be a guaranteed failure.
  const allModeBlocked = mode === 'all' && clusterListDenied
  const canSave = canContactServer && nameError === null && shownModeError === null && !allModeBlocked
    && (mode !== 'all' || clusterNamespaces.isSuccess)

  const notFoundCount = shownValidation.invalid.filter((entry) => entry.code === 'NAMESPACE_NOT_FOUND').length
  const existence = existenceNote(shownValidation.existence, shownValidation.validCount, notFoundCount)

  const showScopeSettings = !firstScope || wizardStep === 'scope'
  const showNamespaceSettings = !firstScope || wizardStep === 'namespaces'
  const hasPicker = clusterNamespaces.isSuccess && clusterNamespaceItems.length > 0
  const showManualInput = !firstScope || manualEntry || (!hasPicker && !clusterNamespaces.isPending)
  const showPreviews = !firstScope || showManualInput || shownValidation.invalidCount > 0
  const moveToStep = (step: typeof wizardStep) => {
    focusWizardHeading.current = true
    setWizardStep(step)
  }

  useEffect(() => {
    if (!focusWizardHeading.current) return
    focusWizardHeading.current = false
    // Item 05: on the denied first-scope path the manual input is the working
    // field, so focus lands there instead of the step heading.
    if (firstScope && mode === 'list' && clusterNamespaces.isError) return
    wizardHeading.current?.focus({ preventScroll: true })
  }, [wizardStep, firstScope, mode, clusterNamespaces.isError])

  // Item 05: when listing is denied on the first scope, the manual path is the
  // way forward — put the keyboard where the work happens.
  useEffect(() => {
    if (firstScope && mode === 'list' && clusterNamespaces.isError && showManualInput) manualInput.current?.focus()
  }, [firstScope, mode, wizardStep, clusterNamespaces.isError, showManualInput])

  const namespacePicker = hasPicker ? (
    <div className="grid gap-2 rounded-md border border-kp-overlay-0 bg-kp-surface-1 p-2.5" aria-label="Namespaces in this cluster">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-content font-semibold text-kp-text">Namespaces in this cluster ({clusterNamespaceItems.length})</span>
        <Input aria-label="Filter cluster namespaces" value={pickerFilter} maxLength={63} placeholder="Filter namespaces…" className="w-44" onChange={(event) => {
          setPickerFilter(event.target.value)
          setPickerLimit(namespacePickerPageSize)
        }} />
      </div>
      <div className="grid max-h-36 content-start gap-1 overflow-y-auto">
        {listedNamespaces.slice(0, pickerLimit).map((namespace) => {
          const picked = shownValidation.valid.includes(namespace.name)
          return (
            <button
              key={namespace.name}
              type="button"
              aria-pressed={picked}
              disabled={parsed.error !== null}
              onClick={() => toggleItem(namespace.name, picked)}
              className={`control flex items-center justify-between gap-2 px-2 text-left text-content transition-colors disabled:opacity-50 ${picked ? 'bg-kp-accent-bg font-bold text-kp-mauve' : 'text-kp-subtext hover:bg-kp-surface-3 hover:text-kp-text'}`}
            >
              <span className="truncate">{namespace.name}</span>
              {picked ? <span aria-hidden="true">✓</span> : null}
            </button>
          )
        })}
        {listedNamespaces.length === 0 ? <p className="m-0 px-2 py-1 text-content text-kp-overlay-text">No namespace matches this filter.</p> : null}
      </div>
      {listedNamespaces.length > pickerLimit ? <Button type="button" variant="secondary" className="justify-self-start" onClick={() => setPickerLimit((limit) => limit + namespacePickerPageSize)}>Show more namespaces</Button> : null}
      <p className="m-0 text-content text-kp-overlay-text" aria-live="polite">{shownValidation.validCount} selected</p>
    </div>
  ) : null

  return (
    <Card aria-labelledby="scope-editor-title">
      <CardContent className="grid gap-4 p-4">
        <CardHeader>
          <div>
            <h1 id="scope-editor-title" className="text-title text-kp-text">{editing ? `Edit ${scope.name}` : firstScope ? 'Create your first namespace scope' : 'Create a namespace scope'}</h1>
            <p className="mt-0.5 text-content text-kp-overlay-text wrap-anywhere">
              {firstScope ? <>This scope will open by default in <strong className="text-kp-text">{selection.context}</strong>.</> : 'Choose which namespaces to use in this context.'}
            </p>
          </div>
        </CardHeader>

        {firstScope ? (
          <h2 ref={wizardHeading} tabIndex={-1} className="m-0 text-heading text-kp-text">
            {showScopeSettings ? 'Step 1 of 2 · Name and mode' : 'Step 2 of 2 · Namespaces'}
          </h2>
        ) : null}

        {showScopeSettings ? <>
          <div className={firstScope ? 'grid max-w-[420px] gap-3' : 'grid gap-3 md:grid-cols-[minmax(180px,1.4fr)_minmax(100px,0.6fr)_minmax(160px,1fr)]'} aria-label="Scope origin">
            <label className="grid gap-1"><span className="text-content font-semibold text-kp-text">Scope name</span><Input aria-invalid={hasInput && nameError !== null} value={effectiveName} maxLength={120} onChange={(event) => setName(event.target.value)} required /></label>
            {!firstScope ? <>
              <label className="grid gap-1"><span className="text-content text-kp-overlay-text">Profile</span><Input aria-label="Scope cluster profile" value={String(selection.clusterProfileId)} readOnly /></label>
              <label className="grid gap-1"><span className="text-content text-kp-overlay-text">Context</span><Input aria-label="Scope context" value={selection.context} readOnly /></label>
            </> : null}
          </div>

          <fieldset className="m-0 grid max-w-[620px] grid-cols-1 gap-2 border-0 p-0 sm:grid-cols-2">
            <legend className="mb-1.5 text-content font-semibold text-kp-text">Mode</legend>
            {scopeModes.map(({ value, label, description }) => (
              <label key={value} className="relative">
                <input type="radio" name="scope-mode" value={value} checked={mode === value} disabled={value === 'all' && clusterListDenied} onChange={() => updateMode(value)} aria-labelledby={`scope-mode-${value}-label`} aria-describedby={`scope-mode-${value}-description`} className="peer absolute opacity-0 pointer-events-none" />
                <span className={`grid gap-0.5 rounded-md border px-3 py-2 text-content transition-colors peer-disabled:cursor-not-allowed peer-disabled:opacity-60 peer-enabled:cursor-pointer peer-focus-visible:outline-2 peer-focus-visible:outline-kp-mauve peer-focus-visible:outline-offset-1 ${mode === value ? 'border-kp-accent-border bg-kp-accent-bg' : 'border-kp-overlay-1 bg-kp-surface-1 peer-enabled:hover:border-kp-overlay-3'}`}>
                  <strong id={`scope-mode-${value}-label`} className={mode === value ? 'text-kp-mauve' : 'text-kp-text'}>{label}</strong>
                  <small id={`scope-mode-${value}-description`} className="text-content text-kp-overlay-text">{value === 'all' && clusterListDenied ? 'Namespace listing is denied for this identity.' : description}</small>
                </span>
              </label>
            ))}
          </fieldset>

          {firstScope && clusterListDenied ? (
            <div className="grid max-w-[620px] gap-2 rounded-md border border-kp-blue-border bg-kp-blue-bg px-3 py-2.5" role="note">
              <p className="m-0 text-content leading-relaxed text-kp-text">Listing every namespace is optional. If you already know your namespace, use it directly — KubePeep will only read what this identity is allowed to read.</p>
              <div><Button variant="secondary" onClick={() => { updateMode('list'); moveToStep('namespaces') }}>I know my namespace</Button></div>
            </div>
          ) : null}
        </> : null}

        {showNamespaceSettings && mode === 'all' ? (
          <p className="m-0 max-w-2xl rounded-md border border-kp-overlay-0 bg-kp-surface-1 px-3 py-2.5 text-content text-kp-subtext" role="note">
            {firstScope ? <>The default scope <strong className="text-kp-text">{effectiveName}</strong> will use all namespaces returned by Kubernetes. </> : 'This scope uses all namespaces returned by Kubernetes. '}
            Namespace listing must be allowed for this identity.
          </p>
        ) : null}
        {showNamespaceSettings && mode === 'list' ? (
          <>
            {firstScope ? namespacePicker : null}
            {firstScope && !hasPicker && clusterNamespaces.isPending && !manualEntry ? <LoadingState label="Loading namespaces…" layout="inline" /> : null}
            {firstScope && (hasPicker || clusterNamespaces.isPending || clusterNamespaces.isError) ? (
              <Button variant="secondary" className="justify-self-start" aria-expanded={showManualInput} onClick={() => setManualEntry(!manualEntry)}>{manualEntry ? 'Hide manual entry' : 'Enter names manually'}</Button>
            ) : null}
            {showManualInput ? <>
            <label className="grid gap-1">
              <span className="text-content font-semibold text-kp-text">Namespace input</span>
              <textarea
                ref={manualInput}
                aria-label="Namespace input"
                value={rawInput}
                onChange={(event) => updateRawInput(event.target.value)}
                rows={firstScope ? 3 : 6}
                placeholder={'payments, billing\ninvoices; observability\ncore'}
                spellCheck={false}
                className="w-full resize-y rounded-md border border-kp-overlay-0 bg-kp-crust px-2.5 py-2 text-content leading-relaxed text-kp-text focus:border-kp-mauve focus:shadow-focus focus:outline-none"
              />
            </label>
            <details className="rounded-md border border-kp-overlay-0 bg-kp-surface-1 px-3 py-2">
              <summary className="cursor-pointer text-content text-kp-sky">How to format the list</summary>
              <div className="mt-2 grid gap-1.5 text-content leading-relaxed text-kp-subtext">
                <p className="m-0">Separate names with commas, semicolons, spaces or one per line:</p>
                <pre className="mono m-0 rounded border border-kp-overlay-0 bg-kp-crust px-2 py-1.5 text-content text-kp-text">{`payments, billing\ninvoices; observability`}</pre>
                <p className="m-0">A JSON string array also works: <code className="mono">["payments", "billing"]</code> or <code className="mono">{'{"namespaces": ["payments"]}'}</code></p>
                <p className="m-0">Simple YAML sequences are accepted:</p>
                <pre className="mono m-0 rounded border border-kp-overlay-0 bg-kp-crust px-2 py-1.5 text-content text-kp-text">{`---\n- payments\n- billing`}</pre>
                <p className="m-0">Lowercase letters, digits, hyphens; 1–63 characters. Invalid names block saving — click a red chip to remove it. Duplicates and empty entries are dropped automatically.</p>
              </div>
            </details>
            </> : null}
            {!firstScope ? namespacePicker : null}
            {clusterListDenied && !existence ? (
              <p className="m-0 text-content text-kp-overlay-text" role="note">Namespace listing is denied for this identity. Enter the names manually.</p>
            ) : null}
          </>
        ) : null}

        {showNamespaceSettings && showPreviews ? <div className="grid grid-cols-2 gap-2 md:grid-cols-4" aria-label="Namespace validation counters">
          <div className="rounded-lg border border-kp-overlay-0 bg-kp-surface-1 px-2.5 py-2"><strong className="block text-title text-kp-text">{shownValidation.validCount}</strong><span className="block text-column uppercase tracking-wider text-kp-overlay-text">valid</span></div>
          <div className="rounded-lg border border-kp-overlay-0 bg-kp-surface-1 px-2.5 py-2"><strong className="block text-title text-kp-text">{shownValidation.duplicateCount}</strong><span className="block text-column uppercase tracking-wider text-kp-overlay-text">duplicates removed</span></div>
          <div className="rounded-lg border border-kp-overlay-0 bg-kp-surface-1 px-2.5 py-2"><strong className="block text-title text-kp-text">{shownValidation.discardedEmptyCount}</strong><span className="block text-column uppercase tracking-wider text-kp-overlay-text">empty removed</span></div>
          <div className="rounded-lg border border-kp-overlay-0 bg-kp-surface-1 px-2.5 py-2"><strong className="block text-title text-kp-text">{shownValidation.invalidCount}</strong><span className="block text-column uppercase tracking-wider text-kp-overlay-text">invalid</span></div>
        </div> : null}

        {showNamespaceSettings && showPreviews && mode === 'list' && (parsed.validation.valid.length > 0 || parsed.validation.invalid.length > 0) ? (
          <div className={`flex min-w-0 flex-wrap content-start gap-1.5 ${firstScope ? 'max-h-24 overflow-y-auto' : ''}`} aria-label="Parsed namespaces">
            {shownValidation.valid.slice(0, maximumPreviewChips).map((namespace) => (
              <button key={`valid-${namespace}`} type="button" className="control inline-flex max-w-full items-center gap-1.5 border border-kp-blue-border bg-kp-blue-bg px-2 text-content text-kp-sky cursor-pointer hover:border-kp-overlay-3" onClick={() => removeItem(namespace)} aria-label={`Remove namespace ${namespace}`} title={`Remove namespace ${namespace}`}>
                <span className="truncate">{namespace}</span><span aria-hidden="true">×</span>
              </button>
            ))}
            {shownValidation.invalid.slice(0, maximumPreviewChips).map(({ input, code }) => (
              <button key={`invalid-${input}`} type="button" className="control inline-flex max-w-full items-center gap-1.5 border border-kp-red-border bg-kp-red-bg px-2 text-content text-kp-red cursor-pointer hover:border-kp-overlay-3" onClick={() => removeItem(input)} aria-label={`Remove ${code === 'NAMESPACE_NOT_FOUND' ? 'namespace not found in cluster' : 'invalid namespace'} ${input}`} title={`${input}: ${code === 'NAMESPACE_NOT_FOUND' ? 'Not found in the cluster list — click to remove' : 'Remove this entry from the input'}`}>
                <span className="truncate">{input}</span><span aria-hidden="true">×</span>
              </button>
            ))}
          </div>
        ) : null}
        {showNamespaceSettings && showPreviews && mode === 'list' && shownValidation.valid.length + shownValidation.invalid.length > maximumPreviewChips ? (
          <p className="m-0 text-content text-kp-overlay-text" role="note">
            Showing the first {maximumPreviewChips} of {shownValidation.validCount + shownValidation.invalidCount} entries; the counters above cover the whole input.
          </p>
        ) : null}

        {showNamespaceSettings && mode === 'all' && clusterNamespaces.isPending ? <LoadingState label="Loading namespaces…" layout="inline" /> : null}
        {showNamespaceSettings && mode === 'all' && clusterNamespaces.isError && !clusterListDenied ? (
          <Button variant="secondary" className="justify-self-start" onClick={() => void clusterNamespaces.refetch()}>Retry namespaces</Button>
        ) : null}
        {showNamespaceSettings && mode === 'all' && clusterNamespaces.isSuccess && defaultNamespace && !effectiveDefaultNamespace ? (
          <p role="status" className="m-0 text-content text-kp-overlay-text">The previous initial namespace is no longer listed. Choose another namespace or use automatic selection.</p>
        ) : null}
        {showNamespaceSettings && (!firstScope || mode === 'all' || shownValidation.validCount > 1) ? <label className="grid min-w-0 max-w-[340px] gap-1">
          <span className="text-content font-semibold text-kp-text">Initial namespace</span>
          <Select aria-label="Initial namespace" value={effectiveDefaultNamespace} onChange={(event) => setDefaultNamespace(event.target.value)} disabled={namespaceChoices.length === 0}>
            <option value="">{mode === 'all' ? 'Choose automatically' : 'Choose a valid namespace'}</option>
            {namespaceChoices.map((namespace) => <option key={namespace} value={namespace}>{namespace}</option>)}
          </Select>
        </label> : null}

        {showNamespaceSettings && mode === 'list' && autoCheckState === 'running' ? <p className="m-0 text-content text-kp-overlay-text" role="status">Checking the names against the cluster…</p> : null}
        {showNamespaceSettings && mode === 'list' && autoCheckState === 'error' && rawInput.trim() !== '' ? <p className="m-0 text-content text-kp-yellow" role="status">The automatic cluster check could not run. Use Validate with cluster to retry.</p> : null}
        {showNamespaceSettings && existence && (!firstScope || !hasPicker || manualEntry || notFoundCount > 0) ? (
          <p className={`m-0 rounded-r-md border-l-2 px-3 py-2 text-content leading-relaxed ${existence.tone === 'amber' ? 'border-kp-yellow-border bg-kp-yellow-bg text-kp-yellow' : 'border-kp-blue-border bg-kp-blue-bg text-kp-subtext'}`} role="status">
            {existence.text}
          </p>
        ) : null}
        {!firstScope && serverValidation?.existence.checked === false && serverValidation.existence.reasonCode !== 'LOCAL_VALIDATION_ONLY' ? (
          <p className="m-0 text-content text-kp-overlay-text" role="status">Existence was not checked: {serverValidation.existence.reasonCode ?? 'permission unavailable'}.</p>
        ) : null}
        {validation.isError ? <p className="m-0 text-content text-kp-red" role="alert">{messageFor(validation.error)}</p> : null}
        {save.isError ? <p className="m-0 text-content text-kp-red" role="alert">{messageFor(save.error)}</p> : null}
        {!firstScope && save.isSuccess ? <p className="m-0 text-content text-kp-green" role="status">Scope “{save.data.name}” was {editing ? 'updated' : 'saved'}.</p> : null}

        {showNamespaceSettings && rawInput.trim() !== '' && shownModeError ? <p className="m-0 text-content text-kp-red" role="alert">{shownModeError}</p> : null}
        {allModeBlocked ? (
          <p className="m-0 rounded-r-md border-l-2 border-kp-yellow-border bg-kp-yellow-bg px-3 py-2 text-content leading-relaxed text-kp-yellow" role="alert">
            This identity cannot list all namespaces. Choose <strong>List</strong> and enter the names manually.
          </p>
        ) : null}
        {hasInput && nameError ? <p className="m-0 text-content text-kp-red" role="alert">{nameError}</p> : null}
        {showNamespaceSettings && notFoundCount > 0 ? (
          <p className="m-0 rounded-r-md border-l-2 border-kp-yellow-border bg-kp-yellow-bg px-3 py-2 text-content leading-relaxed text-kp-yellow" role="note">
            Names marked <strong>not found</strong> do not exist in the cluster above — click their chips to remove them, or switch to the right cluster. Saving stays blocked while they are listed.
          </p>
        ) : null}
        {sessionError ? (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-r-md border-l-2 border-kp-red-border bg-kp-red-bg/50 px-3 py-2.5" role="alert">
            <span className="text-content text-kp-red">{sessionError}</span>
            {onSessionRetry ? <Button variant="secondary" onClick={onSessionRetry}>Retry session</Button> : null}
          </div>
        ) : null}
        {showNamespaceSettings && !csrfToken && !sessionError ? <p className="m-0 text-content text-kp-overlay-text" role="status">Connecting to the local session…</p> : null}

        <div className="flex flex-wrap justify-end gap-2">
          {firstScope && showScopeSettings ? (
            <Button onClick={() => moveToStep('namespaces')} disabled={nameError !== null || allModeBlocked}>Continue</Button>
          ) : <>
            {firstScope ? <Button variant="secondary" className="mr-auto" onClick={() => moveToStep('scope')} disabled={save.isPending}>Back</Button> : null}
            {editing ? <Button variant="secondary" onClick={() => onCancel?.()} disabled={save.isPending}>Cancel edit</Button> : null}
            {(!firstScope || manualEntry) ? <Button variant="secondary" onClick={() => updateRawInput('')} disabled={mode === 'all' || rawInput === ''}>Clear</Button> : null}
            {(!firstScope || showManualInput && mode === 'list') ? <Button variant="secondary" onClick={() => validation.mutate()} disabled={!canValidate}>
              {validation.isPending ? 'Validating…' : 'Validate with cluster'}
            </Button> : null}
            <Button onClick={() => save.mutate()} disabled={!canSave} title={canSave ? undefined : (nameError ?? shownModeError ?? 'Waiting for the local session.')}>
              {save.isPending ? (editing ? 'Updating…' : 'Saving…') : editing ? 'Update scope' : firstScope ? 'Create default scope' : 'Save scope'}
            </Button>
          </>}
        </div>
      </CardContent>
    </Card>
  )
}

export function NamespaceScopeEditor() {
  const queryClient = useQueryClient()
  const [editingScopeId, setEditingScopeId] = useState<number | null>(null)
  const [deleteScopeId, setDeleteScopeId] = useState<number | null>(null)
  const [replacementScopeId, setReplacementScopeId] = useState<number | null>(null)
  const [returnToSetup, setReturnToSetup] = useState(false)
  const [firstCreated, setFirstCreated] = useState<NamespaceScope | null>(null)
  const status = useQuery({ queryKey: ['local-status'], queryFn: ({ signal }) => getStatus(signal), staleTime: 15_000, retry: false })
  const session = useQuery({ queryKey: ['session'], queryFn: ({ signal }) => getSession(signal), staleTime: 5 * 60_000, retry: false })
  const scopes = useQuery({
    queryKey: ['namespace-scopes', status.data?.selection?.generation],
    queryFn: ({ signal }) => getNamespaceScopeOptions(signal),
    enabled: status.data?.selection !== null && status.data?.selection !== undefined,
    retry: false,
  })
  const reconcile = async () => {
    setEditingScopeId(null)
    setDeleteScopeId(null)
    setReplacementScopeId(null)
    setReturnToSetup(false)
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['local-status'] }),
      queryClient.invalidateQueries({ queryKey: ['namespace-scopes'] }),
      queryClient.invalidateQueries({ queryKey: ['permissions'] }),
      queryClient.invalidateQueries({ queryKey: ['dashboard'] }),
    ])
    queryClient.removeQueries({ queryKey: ['session'] })
  }
  const selection = status.data?.selection ?? null
  const selectScope = useMutation({
    mutationFn: (scope: NamespaceScope) => {
      if (!selection || !session.data) throw new Error('Scope selection is not ready.')
      return selectNamespaceScope(scope.id, { expectedGeneration: selection.generation }, session.data.csrfToken)
    },
    onSuccess: reconcile,
  })
  const markDefault = useMutation({
    mutationFn: (scope: NamespaceScope) => {
      if (!selection || !session.data) throw new Error('Default scope selection is not ready.')
      return setDefaultNamespaceScope(scope.id, { expectedGeneration: selection.generation }, session.data.csrfToken)
    },
    onSuccess: reconcile,
  })
  const deleteScope = useMutation({
    mutationFn: ({ scope, replacement, setup }: { scope: NamespaceScope; replacement: number | null; setup: boolean }) => {
      if (!selection || !session.data) throw new Error('Scope deletion is not ready.')
      return deleteNamespaceScope(scope.id, {
        confirmed: true,
        version: scope.version,
        ...(replacement === null ? {} : { replacementScopeId: replacement }),
        ...(setup ? { returnToSetup: true } : {}),
        expectedGeneration: selection.generation,
      }, session.data.csrfToken)
    },
    onSuccess: reconcile,
  })

  if (status.isPending) {
    return <StatePanel kind="loading" title="Loading namespace scopes">Checking the active context and generation.</StatePanel>
  }
  if (status.isError) {
    return <StatePanel kind="offline" title="Namespace scopes are offline">The local API could not be reached.</StatePanel>
  }
  if (!selection) {
    return <StatePanel kind="empty" title="Select a context first">Namespace scopes are always bound to an explicit cluster profile and context.</StatePanel>
  }
  if (scopes.isPending) {
    return <StatePanel kind="loading" title="Loading namespace scopes">Checking for saved scopes in this context.</StatePanel>
  }
  if (scopes.isError) {
    return <StatePanel kind="error" title="Could not load namespace scopes" action={<Button onClick={() => void scopes.refetch()}>Retry</Button>}>Try loading the saved scopes again.</StatePanel>
  }

  const scopeList = scopes.data
  const selectionKey = `${selection.clusterProfileId}:${selection.context}`
  const sessionError = session.isError ? 'Could not establish a local session. Retry before saving.' : null
  const retrySession = () => void queryClient.invalidateQueries({ queryKey: ['session'] })
  if (scopeList.length === 0) {
    return (
      <div className="max-w-[720px]">
        <NamespaceScopeForm
          key={`${selectionKey}:first`}
          selection={selection}
          csrfToken={session.data?.csrfToken ?? null}
          sessionError={sessionError}
          onSessionRetry={retrySession}
          firstScope
          onSaved={(created) => {
            setFirstCreated(created)
            void reconcile()
          }}
        />
      </div>
    )
  }

  const editingScope = scopeList.find((scope) => scope.id === editingScopeId) ?? null
  const deleteTarget = scopeList.find((scope) => scope.id === deleteScopeId) ?? null
  const deletingActive = deleteTarget?.id === selection.scopeId
  const deletingDefault = deleteTarget?.isDefault === true
  const needsResolution = deletingActive || deletingDefault
  const replacementCandidates = needsResolution && deleteTarget ? scopeList.filter((scope) => scope.id !== deleteTarget.id) : []
  const deletionReady = deleteTarget !== null && (!needsResolution || replacementScopeId !== null || (deletingDefault && returnToSetup))
  const actionPending = selectScope.isPending || markDefault.isPending || deleteScope.isPending

  return (
    <div className="grid max-w-[1040px] gap-4">
      {firstCreated && scopeList.some((scope) => scope.id === firstCreated.id && scope.clusterProfileId === firstCreated.clusterProfileId && scope.context === firstCreated.context) ? (
        <p className="m-0 text-content text-kp-green" role="status">Scope “{firstCreated.name}” was saved{firstCreated.isDefault ? ' as the default' : ''}.</p>
      ) : null}
      <NamespaceScopeForm
        key={editingScope ? `edit-${editingScope.id}-${editingScope.version}` : `${selectionKey}:create`}
        selection={selection}
        csrfToken={session.data?.csrfToken ?? null}
        sessionError={sessionError}
        onSessionRetry={retrySession}
        scope={editingScope}
        suggestedName={suggestScopeName(scopeList)}
        onCancel={() => setEditingScopeId(null)}
        onSaved={() => void reconcile()}
      />
      <Card aria-labelledby="saved-scopes-title">
        <CardContent className="grid gap-3 p-4">
          <CardHeader>
            <div>
              <h2 id="saved-scopes-title" className="text-heading text-kp-text">Namespace scopes</h2>
              <p className="mt-0.5 text-content text-kp-overlay-text">Choose exactly one default for this context. It opens automatically whenever this context becomes active.</p>
            </div>
          </CardHeader>
          {scopeList.length > 0 && !scopeList.some((scope) => scope.isDefault) ? (
            <p className="m-0 rounded-r-md border-l-2 border-kp-yellow-border bg-kp-yellow-bg px-3 py-2 text-content text-kp-yellow" role="alert">This context has no default scope. Mark one below before browsing cluster resources.</p>
          ) : null}
          {scopeList.length ? (
            <ul className="m-0 grid list-none gap-2 p-0">
              {scopeList.map((scope) => (
                <li key={scope.id} className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-kp-overlay-0 bg-kp-surface-1 px-3 py-2.5">
                  <div className="min-w-0"><strong className="block text-content text-kp-text">{scope.name}</strong><small className="block text-content text-kp-overlay-text">{scope.context} · {scope.mode === 'all' ? 'All namespaces' : `${scope.namespaces.length} ${scope.namespaces.length === 1 ? 'namespace' : 'namespaces'}`}</small></div>
                  <div className="flex flex-wrap items-center justify-end gap-2">
                    {!scope.isDefault ? (
                      <Button variant="secondary" disabled={!session.data || actionPending} onClick={() => markDefault.mutate(scope)}>Make default</Button>
                    ) : null}
                    {selection.scopeId === scope.id ? <Badge variant="healthy">active</Badge> : (
                      <Button disabled={!session.data || actionPending} onClick={() => selectScope.mutate(scope)}>Select {scope.name}</Button>
                    )}
                    <Button variant="secondary" disabled={actionPending} onClick={() => {
                      setEditingScopeId(scope.id)
                      setDeleteScopeId(null)
                    }}>Edit {scope.name}</Button>
                    <Button variant="danger" disabled={!session.data || actionPending} onClick={() => {
                      setDeleteScopeId(scope.id)
                      setReplacementScopeId(null)
                      setReturnToSetup(false)
                    }}>Delete {scope.name}</Button>
                  </div>
                </li>
              ))}
            </ul>
          ) : null}
          {selectScope.isError ? <p className="m-0 text-content text-kp-red" role="alert">{messageFor(selectScope.error)}</p> : null}
          {markDefault.isError ? <p className="m-0 text-content text-kp-red" role="alert">{messageFor(markDefault.error)}</p> : null}
          {deleteScope.isError ? <p className="m-0 text-content text-kp-red" role="alert">{messageFor(deleteScope.error)}</p> : null}
          {deleteTarget ? (
            <div role="alertdialog" aria-labelledby="scope-delete-title" className="grid gap-3 rounded-lg border border-kp-red-border bg-kp-red-bg/50 p-3.5">
              <div>
                <strong id="scope-delete-title" className="block text-content text-kp-text">Delete “{deleteTarget.name}”?</strong>
                <p className="m-0 mt-1 text-content text-kp-subtext">This removes the local scope definition. Kubernetes resources are not modified.</p>
              </div>
              {needsResolution ? (
                <label className="grid max-w-[360px] gap-1">
                  <span className="text-column uppercase tracking-wider text-kp-overlay-text">{deletingDefault ? 'Replacement default scope' : 'Replacement active scope'}</span>
                  <Select aria-label="Replacement scope" value={replacementScopeId ?? ''} onChange={(event) => {
                    setReplacementScopeId(event.target.value ? Number(event.target.value) : null)
                    if (event.target.value) setReturnToSetup(false)
                  }}>
                    <option value="">Choose a replacement</option>
                    {replacementCandidates.map((scope) => <option key={scope.id} value={scope.id}>{scope.name}</option>)}
                  </Select>
                </label>
              ) : null}
              {deletingDefault ? (
                <label className="flex max-w-[520px] items-start gap-2 text-content text-kp-subtext">
                  <input type="checkbox" checked={returnToSetup} onChange={(event) => {
                    setReturnToSetup(event.target.checked)
                    if (event.target.checked) setReplacementScopeId(null)
                  }} />
                  Return this context to default scope setup after deletion. Resource browsing stays blocked until another default is chosen.
                </label>
              ) : null}
              {deletingActive && !deletingDefault && replacementCandidates.length === 0 ? <p className="m-0 text-content text-kp-red">Create another scope before deleting the active scope.</p> : null}
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="secondary" onClick={() => {
                  setDeleteScopeId(null)
                  setReplacementScopeId(null)
                  setReturnToSetup(false)
                }} disabled={deleteScope.isPending}>Cancel deletion</Button>
                <Button variant="danger" disabled={!deletionReady || deleteScope.isPending} onClick={() => deleteScope.mutate({ scope: deleteTarget, replacement: replacementScopeId, setup: returnToSetup })}>
                  {deleteScope.isPending ? 'Deleting…' : `Confirm delete ${deleteTarget.name}`}
                </Button>
              </div>
            </div>
          ) : null}
        </CardContent>
      </Card>
    </div>
  )
}
