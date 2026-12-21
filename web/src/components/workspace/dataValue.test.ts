import { afterEach, expect, it, vi } from 'vitest'
import { decodeBase64Utf8, encodeBase64Utf8, fromPlaintext, saveDataValue, toPlaintext } from './dataValue'
import type { SelectionSummary } from '../../api/types'

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

const selection = { clusterProfileId: 1, context: 'dev', generation: 'gen_1' } as SelectionSummary

it('round-trips UTF-8 text through Base64', () => {
	const text = 'ação‑ç‑emoji‑🎉\nline2'
	const encoded = encodeBase64Utf8(text)
	const decoded = decodeBase64Utf8(encoded)
	expect(decoded.validUtf8).toBe(true)
	expect(decoded.text).toBe(text)
	expect(toPlaintext(encoded, 'base64')).toBe(text)
	expect(fromPlaintext(text, 'base64')).toBe(encoded)
})

it('passes UTF-8 text through unchanged', () => {
	expect(toPlaintext('plain', 'utf-8')).toBe('plain')
	expect(fromPlaintext('plain', 'utf-8')).toBe('plain')
})

it('flags non-UTF-8 binary as not valid text', () => {
	const binary = btoa(String.fromCharCode(0xff, 0xfe, 0x00))
	const decoded = decodeBase64Utf8(binary)
	expect(decoded.validUtf8).toBe(false)
})

it('saveDataValue patches only the targeted key and re-encodes Base64', async () => {
	const original = [
		'apiVersion: v1',
		'kind: Secret',
		'metadata:',
		'  name: store',
		'  namespace: payments',
		'  uid: uid-1',
		'  resourceVersion: "17"',
		'data:',
		'  keep: a2VlcA==',
		'  target: b2xk',
	].join('\n')
	let putBody: { yaml: string; expectedUid: string; expectedResourceVersion: string; action: string } | null = null
	vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
		const path = String(input)
		const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } })
		if (path.endsWith('/yaml')) {
			if (init?.method === 'PUT') { putBody = JSON.parse(String(init.body)); return json({ accepted: true, resourceVersion: '18' }) }
			return json({ yaml: original, kind: 'Secret', updateCapability: 'yaml.secrets.update', generation: 'gen_1' })
		}
		if (path.endsWith('/api/v1/session')) return json({ csrfToken: 'csrf', generation: 'gen_1' })
		throw new Error(`unexpected ${path}`)
	}))
	await saveDataValue({ collection: 'secrets', namespace: 'payments', name: 'store', selection, key: 'target', field: 'data', encoding: 'base64', plaintext: 'new-value' })
	expect(putBody).not.toBeNull()
	expect(putBody!.action).toBe('updateResource')
	expect(putBody!.expectedUid).toBe('uid-1')
	expect(putBody!.expectedResourceVersion).toBe('17')
	expect(putBody!.yaml).toContain(`target: ${encodeBase64Utf8('new-value')}`)
	expect(putBody!.yaml).toContain('keep: a2VlcA==')
	expect(putBody!.yaml).not.toContain('target: b2xk')
})

it('saveDataValue writes UTF-8 ConfigMap data as plain text', async () => {
	const original = [
		'apiVersion: v1',
		'kind: ConfigMap',
		'metadata:',
		'  name: cfg',
		'  namespace: payments',
		'  uid: uid-2',
		'  resourceVersion: "5"',
		'data:',
		'  key: old',
	].join('\n')
	let putYaml = ''
	vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
		const path = String(input)
		const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } })
		if (path.endsWith('/yaml')) {
			if (init?.method === 'PUT') { putYaml = JSON.parse(String(init.body)).yaml; return json({ accepted: true, resourceVersion: '6' }) }
			return json({ yaml: original, kind: 'ConfigMap', updateCapability: 'yaml.configmaps.update', generation: 'gen_1' })
		}
		if (path.endsWith('/api/v1/session')) return json({ csrfToken: 'csrf', generation: 'gen_1' })
		throw new Error(`unexpected ${path}`)
	}))
	await saveDataValue({ collection: 'configmaps', namespace: 'payments', name: 'cfg', selection, key: 'key', field: 'data', encoding: 'utf-8', plaintext: 'new plain' })
	expect(putYaml).toContain('key: new plain')
})
