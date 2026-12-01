import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { SelectionSummary } from '../../api/types'
import { ResourceYamlEditor } from './ResourceYamlEditor'

// These tests isolate save authorization and draft preservation; browser tests exercise the real editor.
vi.mock('../YamlCodeEditor', () => ({ YamlCodeEditor: ({ id, value, disabled, onChange, describedBy }: { id: string; value: string; disabled: boolean; onChange: (value: string) => void; describedBy?: string }) => <textarea id={id} aria-describedby={describedBy} value={value} disabled={disabled} onChange={event => onChange(event.target.value)} /> }))

const selection = { clusterProfileId: 1, context: 'dev', generation: 'gen_yaml' } as SelectionSummary
const json = (data: unknown, status = 200) => new Response(JSON.stringify(status === 200 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
function setup(collection = 'pods', kind = 'Pod', namespace: string | null = 'payments', allowed = true, saveStatus = 200) {
  const document = JSON.stringify({ apiVersion: 'v1', kind, metadata: { name: 'sample', ...(namespace ? { namespace } : {}), uid: 'uid-sample', resourceVersion: '17' }, data: { key: kind === 'Secret' ? 'b3JpZ2luYWwtdmFsdWU=' : 'original-value' } }, null, 2)
  const requests: { path: string; init?: RequestInit }[] = []
  const fetchMock = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const path = String(input); requests.push({ path, init })
    if (path.startsWith('/api/v1/permissions')) return json({ generation: selection.generation, complete: true, errors: [], decisions: [{ capabilityId: `yaml.${collection}.update`, namespace: namespace ?? '', resourceName: 'sample', decision: allowed ? 'allowed' : 'denied' }] })
    if (path === '/api/v1/session') return json({ csrfToken: 'csrf-yaml', generation: selection.generation })
    if (path.endsWith('/yaml')) return init?.method === 'PUT'
      ? json(saveStatus === 200 ? { accepted: true, resourceVersion: '18' } : { code: saveStatus === 409 ? 'CONFLICT' : 'VALIDATION_FAILED', message: 'Rejected' }, saveStatus)
      : json({ yaml: document, kind, generation: selection.generation, updateCapability: `yaml.${collection}.update` })
    throw new Error(`Unexpected request: ${path}`)
  })
  vi.stubGlobal('fetch', fetchMock)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const view = render(<QueryClientProvider client={client}><ResourceYamlEditor collection={collection} namespace={namespace} name="sample" selection={selection} /></QueryClientProvider>)
  return { document, requests, client, view, fetchMock }
}
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it.each([['pods', 'Pod', 'payments'], ['configmaps', 'ConfigMap', 'payments'], ['secrets', 'Secret', 'payments'], ['nodes', 'Node', null], ['cluster-roles', 'ClusterRole', null]])('edits and saves %s with exact authorization and optimistic preconditions', async (collection, kind, namespace) => {
  const { requests, document, client } = setup(collection!, kind!, namespace)
  expect(requests.some(({ path }) => path.endsWith('/yaml'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  const edit = await screen.findByRole('button', { name: 'Edit YAML' })
  await waitFor(() => expect(edit).toBeEnabled())
  fireEvent.click(edit)
  fireEvent.change(screen.getByLabelText(`${kind} YAML`, { exact: true }), { target: { value: document.replace(kind === 'Secret' ? 'b3JpZ2luYWwtdmFsdWU=' : 'original-value', kind === 'Secret' ? 'ZWRpdGVkLXZhbHVl' : 'edited-value') } })
  fireEvent.click(screen.getByRole('button', { name: `Save ${kind}` }))
  expect(await screen.findByText(`${kind} saved. Load YAML to inspect the new version.`)).toBeVisible()
  const saved = requests.find(({ init }) => init?.method === 'PUT')!
  expect(saved.path).toBe(`/api/v1/resources/${collection}/${namespace ? namespace + '/' : ''}sample/yaml`)
  expect(saved.init?.headers).toMatchObject({ 'X-KubePeep-CSRF': 'csrf-yaml' })
  expect(JSON.parse(String(saved.init?.body))).toMatchObject({ confirmed: true, action: 'updateResource', consequenceCode: 'UPDATE_RESOURCE', expectedGeneration: 'gen_yaml', expectedUid: 'uid-sample', expectedResourceVersion: '17', target: { namespace: namespace ?? '', kind, name: 'sample' }, yaml: expect.stringContaining(kind === 'Secret' ? 'ZWRpdGVkLXZhbHVl' : 'edited-value') })
  expect(JSON.stringify(client.getQueryCache().getAll().map((query) => query.state.data))).not.toContain('original-value')
  expect(client.getMutationCache().getAll()).toHaveLength(0)
})

it.each([400, 409])('preserves the draft after a %s response', async (status) => {
  const { document } = setup('pods', 'Pod', 'payments', true, status)
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  const edit = await screen.findByRole('button', { name: 'Edit YAML' })
  await waitFor(() => expect(edit).toBeEnabled()); fireEvent.click(edit)
  const draft = document.replace('original-value', 'unsaved-value')
  fireEvent.change(screen.getByLabelText('Pod YAML'), { target: { value: draft } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Pod' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(/draft is preserved/i)
  expect(screen.getByLabelText('Pod YAML')).toHaveValue(draft)
  expect(screen.getByRole('button', { name: 'Save Pod' })).toBeEnabled()
})

it('blocks changed identity and invalid documents before sending any write', async () => {
  const { document, requests } = setup()
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  const edit = await screen.findByRole('button', { name: 'Edit YAML' })
  await waitFor(() => expect(edit).toBeEnabled()); fireEvent.click(edit)
  for (const draft of ['spec: [invalid', document.replace('uid-sample', 'another-uid')]) {
    fireEvent.change(screen.getByLabelText('Pod YAML'), { target: { value: draft } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Pod' }))
    await screen.findByRole('alert')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Save Pod' })).toBeEnabled())
  }
  expect(requests.some(({ init }) => init?.method === 'PUT')).toBe(false)
})

it('keeps authorized reads available when updating is denied', async () => {
  setup('secrets', 'Secret', 'payments', false)
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  expect(await screen.findByRole('button', { name: 'Edit YAML' })).toBeDisabled()
  expect(screen.getByText(/Read only/)).toBeVisible()
  expect(screen.queryByRole('textbox', { name: 'Secret YAML' })).not.toBeInTheDocument()
})

it('aborts an in-flight YAML read on unmount and leaves no payload in query caches', async () => {
  const { fetchMock, view, client } = setup('secrets', 'Secret')
  let signal: AbortSignal | null | undefined
  fetchMock.mockImplementationOnce(async (_input, init) => {
    signal = init?.signal
    return new Promise<Response>(() => undefined)
  })
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  await waitFor(() => expect(signal).toBeDefined())
  view.unmount()
  expect(signal?.aborted).toBe(true)
  expect(JSON.stringify(client.getQueryCache().getAll().map((query) => query.state.data))).not.toContain('original-value')
})

it('cancels a pending diff on close and ignores its response after reopening', async () => {
  const { fetchMock } = setup()
  const open = screen.getByRole('button', { name: 'Diff vs last-applied' })
  expect(open).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  await waitFor(() => expect(open).toBeEnabled())

  let finishClosedRequest!: (response: Response) => void
  const closedRequest = new Promise<Response>((resolve) => { finishClosedRequest = resolve })
  fetchMock.mockReturnValueOnce(closedRequest)
  fireEvent.click(open)
  await waitFor(() => expect(fetchMock.mock.lastCall?.[0]).toBe('/api/v1/resources/pods/payments/sample/yaml-diff'))
  const signal = fetchMock.mock.lastCall?.[1]?.signal
  expect(signal?.aborted).toBe(false)
  expect(screen.getByText('Computing diff…')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Close diff' }))
  expect(signal?.aborted).toBe(true)
  expect(open).toHaveAttribute('aria-expanded', 'false')

  fetchMock.mockResolvedValueOnce(json({ absent: false, truncated: false, lines: [{ kind: 'added', text: 'new comparison' }] }))
  fireEvent.click(open)
  const diff = await screen.findByRole('region', { name: 'YAML diff against last-applied' })
  await act(async () => finishClosedRequest(json({ absent: true, truncated: false, lines: [] })))
  expect(diff).toBeVisible()
  expect(diff).toHaveTextContent('new comparison')
})

it('preserves Base64 exactly and refuses to silently save UTF-8 in Secret.data', async () => {
  const { document, requests } = setup('secrets', 'Secret')
  fireEvent.click(screen.getByRole('button', { name: 'Load authorized YAML' }))
  const edit = await screen.findByRole('button', { name: 'Edit YAML' })
  await waitFor(() => expect(edit).toBeEnabled()); fireEvent.click(edit)
  expect(screen.getByLabelText('Secret YAML')).toHaveValue(document)
  fireEvent.change(screen.getByLabelText('Secret YAML'), { target: { value: document.replace('b3JpZ2luYWwtdmFsdWU=', 'ação em UTF-8') } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Secret' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('data values must be valid Base64')
  expect(requests.some(({ init }) => init?.method === 'PUT')).toBe(false)
  const encoded = btoa(String.fromCharCode(...new TextEncoder().encode('ação em UTF-8')))
  fireEvent.change(screen.getByLabelText('Secret YAML'), { target: { value: document.replace('b3JpZ2luYWwtdmFsdWU=', encoded) } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Secret' }))
  await screen.findByText('Secret saved. Load YAML to inspect the new version.')
  const payload = JSON.parse(String(requests.find(({ init }) => init?.method === 'PUT')!.init!.body))
  expect(JSON.parse(payload.yaml).data.key).toBe(encoded)
})
