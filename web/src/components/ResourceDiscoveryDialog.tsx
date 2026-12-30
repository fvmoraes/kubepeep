import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pin, RefreshCw, X } from 'lucide-react'

import { getResourceDiscovery } from '../api/client'
import type { DynamicResource, SelectionSummary } from '../api/types'
import { dynamicCollection } from '../navigation/dynamic'
import { emptyManualResource, parseResourceShorthand, validateManualResource, type ManualResourceErrors, type ManualResourceInput } from '../navigation/manualResource'
import { buildCatalogSearchIndex } from '../navigation/resourceSearch'
import { Button, Input, Select } from './ui'
import { errorMessage } from './resource/errors'
import { catalogQueryKey, syncedAgo, useResourceCatalog } from './resource/useResourceCatalog'

const pageSize = 100

function scopeLabel(resource: DynamicResource) { return resource.namespaced ? 'Namespaced' : 'Cluster' }

/**
 * Adds a custom resource view. The catalog is read from the local cache, so the
 * list and the search work immediately, while discovery keeps running in the
 * background and the list updates in place. A resource can also be registered
 * by Group, Version and Resource without waiting for discovery at all.
 */
export function ResourceDiscoveryDialog({ selection, views, busy, maxViews, onClose, onAdd }: {
  selection: SelectionSummary
  views: DynamicResource[]
  busy: boolean
  maxViews: number
  onClose: () => void
  onAdd: (resource: DynamicResource) => Promise<void>
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const queryClient = useQueryClient()
  const [search, setSearch] = useState('')
  const [limit, setLimit] = useState(pageSize)
  const [saveError, setSaveError] = useState('')
  const [manualOpen, setManualOpen] = useState(false)
  const [manual, setManual] = useState<ManualResourceInput>(emptyManualResource)
  const [manualErrors, setManualErrors] = useState<ManualResourceErrors>({})
  const catalog = useResourceCatalog(selection)
  const sync = useMutation({
    mutationFn: () => getResourceDiscovery(true, undefined, selection.generation),
    onSuccess: value => queryClient.setQueryData(catalogQueryKey(selection), value),
  })
  useEffect(() => { const element = dialog.current; element?.showModal(); return () => element?.close() }, [])

  const data = catalog.data
  const resources = useMemo(() => data?.resources ?? [], [data?.resources])
  const index = useMemo(() => buildCatalogSearchIndex(resources), [resources])
  const matches = useMemo(() => index.search(search), [index, search])
  const shorthand = useMemo(() => matches.length === 0 ? parseResourceShorthand(search) : null, [matches.length, search])
  const syncing = sync.isPending || Boolean(data?.syncing)
  const ago = syncedAgo(data?.syncedAt)
  const pinnedKeys = useMemo(() => new Set(views.map(dynamicCollection)), [views])
  const full = views.length >= maxViews

  function close() {
    dialog.current?.close()
    onClose()
  }
  async function pin(resource: DynamicResource) {
    setSaveError('')
    try { await onAdd(resource) } catch (error) { setSaveError(errorMessage(error)) }
  }
  function submitManual(event: FormEvent) {
    event.preventDefault()
    const { resource, errors } = validateManualResource(manual)
    setManualErrors(errors)
    if (!resource) return
    // The catalog is authoritative for Kind, aliases and scope when it knows the resource.
    const known = resources.find(candidate => candidate.group === resource.group && candidate.version === resource.version && candidate.resource === resource.resource)
    void pin(known ?? resource)
  }
  function openManual(prefill?: Pick<ManualResourceInput, 'group' | 'version' | 'resource'>) {
    if (prefill) setManual(current => ({ ...current, ...prefill }))
    setManualOpen(true)
  }
  const setField = (field: keyof ManualResourceInput) => (event: { target: { value: string } }) => setManual(current => ({ ...current, [field]: event.target.value }))

  let status: string
  if (!data && catalog.isPending) status = 'Opening the resource catalog…'
  else if (resources.length === 0 && syncing) status = 'Discovering resources in the background…'
  else status = `${matches.length} ${matches.length === 1 ? 'resource' : 'resources'} available`

  return <dialog ref={dialog} className="resource-discovery-dialog" aria-labelledby="resource-discovery-title" onCancel={event => { event.preventDefault(); close() }}>
    <header className="flex items-center justify-between gap-3"><h2 id="resource-discovery-title" className="m-0 text-title">Add custom resource</h2><Button variant="icon" aria-label="Close resource discovery" onClick={close}><X size={16} aria-hidden="true" /></Button></header>
    <p className="m-0 text-content text-kp-overlay-text">Choose a resource served by {selection.context}. Adding a view saves a shortcut for this context.</p>
    <Input
      autoFocus type="search" aria-label="Search available resources" placeholder="Name, kind, short name, API group or version…" value={search}
      onChange={event => { setSearch(event.target.value); setLimit(pageSize) }}
      onKeyDown={event => { if (event.key === 'Enter' && matches.length === 1 && !pinnedKeys.has(dynamicCollection(matches[0])) && !busy && !full) { event.preventDefault(); void pin(matches[0]) } }}
    />
    <div className="flex items-center justify-between gap-3 text-content">
      <span role="status">{status}</span>
      <Button variant="secondary" disabled={sync.isPending} onClick={() => sync.mutate()}><RefreshCw size={12} className={sync.isPending ? 'animate-spin' : undefined} aria-hidden="true" />{sync.isPending ? 'Syncing…' : 'Sync resources'}</Button>
    </div>
    <p className="m-0 text-column text-kp-overlay-text" data-testid="catalog-sync-info">
      {ago ? `Last synced ${ago}` : 'Not synced yet'}
      {data?.origin === 'disk' ? ' · restored from the local cache' : ''}
      {data?.source ? ` · ${data.source} discovery` : ''}
      {data && !data.fresh && !syncing && ago ? ' · may be out of date' : ''}
      {syncing && ago ? ' · updating…' : ''}
      {(data?.added || data?.removed) ? ` · +${data.added ?? 0} / −${data.removed ?? 0} since the previous sync` : ''}
    </p>
    {catalog.isError || sync.isError || saveError ? <p role="alert" className="m-0 text-content text-kp-red">{saveError || errorMessage(sync.error || catalog.error)}{!saveError && resources.length > 0 ? ' The last known catalog is still shown.' : ''}</p> : null}
    {data?.lastError ? <p role="note" className="m-0 text-content text-kp-yellow">The last sync failed ({data.lastError.code}). Showing the last valid catalog{ago ? ` from ${ago}` : ''}.</p> : null}
    {data?.failures.length ? <details className="text-content text-kp-yellow"><summary>Some API groups could not be refreshed ({data.failures.length})</summary>{data.failures.map((failure, position) => <p key={position}>{failure.groupVersion}: {failure.message} ({failure.code})</p>)}</details> : null}
    {data?.truncated ? <p role="note" className="m-0 text-content text-kp-yellow">The discovery limit was reached. Only the first resources are shown.</p> : null}
    <ul className="resource-discovery-results">
      {matches.slice(0, limit).map(resource => { const pinned = pinnedKeys.has(dynamicCollection(resource)); return <li key={dynamicCollection(resource)}>
        <div className="min-w-0"><strong className="block break-words text-content text-kp-text">{resource.kind} <span className="font-normal text-kp-subtext">{resource.resource}</span></strong><span className="block break-all text-content text-kp-overlay-text">{resource.group || 'core'}/{resource.version} · {scopeLabel(resource)}{resource.shortNames?.length ? ` · ${resource.shortNames.join(', ')}` : ''}</span></div>
        <Button variant="secondary" disabled={pinned || busy || full} aria-label={`${pinned ? 'Pinned' : 'Pin'} ${resource.kind} ${resource.group || 'core'} ${resource.version}`} onClick={() => void pin(resource)}><Pin size={14} aria-hidden="true" />{pinned ? 'Pinned' : 'Pin'}</Button>
      </li> })}
      {!catalog.isPending && matches.length === 0 ? <li className="block text-content text-kp-overlay-text">
        {resources.length === 0 && syncing ? 'The catalog is still loading. You can already add a resource by Group, Version and Resource below.' : 'No matching resources. Try another name, sync the catalog, or add it by Group, Version and Resource below.'}
        {shorthand ? <> <Button variant="ghost" onClick={() => openManual(shorthand)}>Add “{search.trim()}” manually</Button></> : null}
      </li> : null}
    </ul>
    {matches.length > limit ? <Button variant="secondary" onClick={() => setLimit(value => value + pageSize)}>Show more resources</Button> : null}
    <details className="text-content" open={manualOpen} onToggle={event => setManualOpen(event.currentTarget.open)}>
      <summary className="cursor-pointer text-kp-subtext">Add by Group, Version and Resource</summary>
      <form className="mt-2 grid gap-2" onSubmit={submitManual} noValidate>
        <p className="m-0 text-column text-kp-overlay-text">Works even while discovery is running or the API server is slow. The cluster is asked only when you open the list.</p>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <label className="grid gap-1 text-column text-kp-overlay-text">Group
            <Input value={manual.group} onChange={setField('group')} placeholder="example.com (empty for core)" autoComplete="off" spellCheck={false} aria-invalid={Boolean(manualErrors.group)} />
            {manualErrors.group ? <span role="alert" className="text-kp-red">{manualErrors.group}</span> : null}
          </label>
          <label className="grid gap-1 text-column text-kp-overlay-text">Version
            <Input value={manual.version} onChange={setField('version')} placeholder="v1" autoComplete="off" spellCheck={false} aria-invalid={Boolean(manualErrors.version)} />
            {manualErrors.version ? <span role="alert" className="text-kp-red">{manualErrors.version}</span> : null}
          </label>
          <label className="grid gap-1 text-column text-kp-overlay-text">Resource (plural)
            <Input value={manual.resource} onChange={setField('resource')} placeholder="widgets" autoComplete="off" spellCheck={false} aria-invalid={Boolean(manualErrors.resource)} />
            {manualErrors.resource ? <span role="alert" className="text-kp-red">{manualErrors.resource}</span> : null}
          </label>
          <label className="grid gap-1 text-column text-kp-overlay-text">Kind (optional)
            <Input value={manual.kind} onChange={setField('kind')} placeholder="Widget" autoComplete="off" spellCheck={false} aria-invalid={Boolean(manualErrors.kind)} />
            {manualErrors.kind ? <span role="alert" className="text-kp-red">{manualErrors.kind}</span> : null}
          </label>
        </div>
        <label className="grid gap-1 text-column text-kp-overlay-text sm:max-w-56">Scope
          <Select value={manual.scope} onChange={setField('scope')}><option value="namespaced">Namespaced</option><option value="cluster">Cluster-scoped</option></Select>
        </label>
        <div><Button type="submit" variant="secondary" disabled={busy || full}><Pin size={14} aria-hidden="true" />Add resource</Button></div>
      </form>
    </details>
  </dialog>
}
