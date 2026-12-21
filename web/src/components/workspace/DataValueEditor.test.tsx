import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { SelectionSummary } from '../../api/types'
import { EditableDataEntries } from './DataValueEditor'
import { encodeBase64Utf8 } from './dataValue'

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

const selection = { clusterProfileId: 1, context: 'dev', generation: 'gen_1' } as SelectionSummary

function stubFetch(opts: { allowed: boolean; encoding: 'base64' | 'utf-8'; value: string; onChanged?: () => void }) {
	const puts: string[] = []
	const original = [
		'apiVersion: v1',
		'kind: Secret',
		'metadata:',
		'  name: store',
		'  namespace: payments',
		'  uid: uid-1',
		'  resourceVersion: "17"',
		'data:',
		`  target: ${opts.value}`,
	].join('\n')
	vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
		const path = String(input)
		const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } })
		if (path.startsWith('/api/v1/permissions')) return json({ generation: 'gen_1', decisions: [{ capabilityId: 'yaml.secrets.update', namespace: 'payments', resourceName: 'store', decision: opts.allowed ? 'allowed' : 'denied' }] })
		if (path.endsWith('/yaml')) {
			if (init?.method === 'PUT') { puts.push(JSON.parse(String(init.body)).yaml); return json({ accepted: true, resourceVersion: '18' }) }
			return json({ yaml: original, kind: 'Secret', updateCapability: 'yaml.secrets.update', generation: 'gen_1' })
		}
		if (path.endsWith('/api/v1/session')) return json({ csrfToken: 'csrf', generation: 'gen_1' })
		throw new Error(`unexpected ${path}`)
	}))
	return puts
}

function renderEntries(encoding: 'base64' | 'utf-8', value: string) {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
	const onChanged = vi.fn()
	const utils = render(
		<QueryClientProvider client={client}>
			<EditableDataEntries entries={[{ key: 'target', field: 'data', encoding, value, truncated: false }]} collection="secrets" namespace="payments" name="store" selection={selection} onChanged={onChanged} />
		</QueryClientProvider>,
	)
	return { client, onChanged, ...utils }
}

it('decodes a Base64 value for viewing and edits it re-encoded on save', async () => {
	const puts = stubFetch({ allowed: true, encoding: 'base64', value: encodeBase64Utf8('old-secret') })
	const { client, onChanged } = renderEntries('base64', encodeBase64Utf8('old-secret'))
	// Decode view shows plaintext.
	fireEvent.click(await screen.findByRole('button', { name: 'Decode' }))
	expect(screen.getByText('old-secret')).toBeInTheDocument()
	// Edit prefills decoded text and save re-encodes.
	fireEvent.click(await screen.findByRole('button', { name: 'Edit value' }))
	const textarea = screen.getByRole('textbox') as HTMLTextAreaElement
	expect(textarea.value).toBe('old-secret')
	fireEvent.change(textarea, { target: { value: 'new-secret' } })
	fireEvent.click(screen.getByRole('button', { name: 'Save value' }))
	await waitFor(() => expect(onChanged).toHaveBeenCalled())
	expect(puts[0]).toContain(`target: ${encodeBase64Utf8('new-secret')}`)
	client.clear()
})

it('shows Rollback last value only after a manual edit and restores the previous value', async () => {
	const puts = stubFetch({ allowed: true, encoding: 'base64', value: encodeBase64Utf8('old-secret') })
	const { client } = renderEntries('base64', encodeBase64Utf8('old-secret'))
	await screen.findByRole('button', { name: 'Edit value' })
	expect(screen.queryByRole('button', { name: 'Rollback last value' })).not.toBeInTheDocument()
	fireEvent.click(screen.getByRole('button', { name: 'Edit value' }))
	fireEvent.change(screen.getByRole('textbox'), { target: { value: 'new-secret' } })
	fireEvent.click(screen.getByRole('button', { name: 'Save value' }))
	await screen.findByRole('button', { name: 'Rollback last value' })
	fireEvent.click(screen.getByRole('button', { name: 'Rollback last value' }))
	await waitFor(() => expect(puts.length).toBe(2))
	expect(puts[1]).toContain(`target: ${encodeBase64Utf8('old-secret')}`)
	client.clear()
})

it('hides editing when update permission is denied', async () => {
	stubFetch({ allowed: false, encoding: 'base64', value: encodeBase64Utf8('old-secret') })
	const { client } = renderEntries('base64', encodeBase64Utf8('old-secret'))
	await screen.findByRole('button', { name: 'Decode' })
	await waitFor(() => expect(screen.queryByRole('button', { name: 'Edit value' })).not.toBeInTheDocument())
	client.clear()
})

it('edits UTF-8 text as plain text', async () => {
	const puts = stubFetch({ allowed: true, encoding: 'utf-8', value: 'old-plain' })
	const { client } = renderEntries('utf-8', 'old-plain')
	fireEvent.click(await screen.findByRole('button', { name: 'Edit value' }))
	const textarea = screen.getByRole('textbox') as HTMLTextAreaElement
	expect(textarea.value).toBe('old-plain')
	fireEvent.change(textarea, { target: { value: 'new-plain' } })
	fireEvent.click(screen.getByRole('button', { name: 'Save value' }))
	await waitFor(() => expect(puts.length).toBe(1))
	expect(puts[0]).toContain('target: new-plain')
	client.clear()
})
