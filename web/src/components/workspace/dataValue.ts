import { parseDocument } from 'yaml'
import { getResourceYAML, saveResourceYAML } from '../../api/client'
import type { SelectionSummary } from '../../api/types'
import { csrfForGeneration } from '../../actions/csrf'

export type DataEncoding = 'utf-8' | 'base64'
export type DataField = 'data' | 'binaryData'

// decodeBase64Utf8 decodes a Base64 value to UTF-8 text. validUtf8 reports whether
// the bytes are well-formed UTF-8: a binary value that is not text must not be
// edited as plaintext (re-encoding would corrupt it), so the editor offers YAML
// for those instead.
export function decodeBase64Utf8(value: string): { text: string; validUtf8: boolean } {
	const binary = atob(value.replace(/[\r\n]/g, ''))
	const bytes = Uint8Array.from(binary, char => char.charCodeAt(0))
	let validUtf8 = true
	try {
		new TextDecoder('utf-8', { fatal: true }).decode(bytes)
	} catch {
		validUtf8 = false
	}
	return { text: new TextDecoder('utf-8', { fatal: false }).decode(bytes), validUtf8 }
}

// encodeBase64Utf8 encodes UTF-8 text back to Base64 (the inverse of decode).
export function encodeBase64Utf8(plaintext: string): string {
	const bytes = new TextEncoder().encode(plaintext)
	let binary = ''
	bytes.forEach(byte => { binary += String.fromCharCode(byte) })
	return btoa(binary)
}

// toPlaintext returns the editable plaintext for a stored value: decoded for
// Base64, as-is for UTF-8 text.
export function toPlaintext(value: string, encoding: DataEncoding): string {
	return encoding === 'base64' ? decodeBase64Utf8(value).text : value
}

// fromPlaintext returns the stored form for a plaintext edit: re-encoded for
// Base64, as-is for UTF-8 text.
export function fromPlaintext(plaintext: string, encoding: DataEncoding): string {
	return encoding === 'base64' ? encodeBase64Utf8(plaintext) : plaintext
}

export interface SaveDataValueOptions {
	collection: string
	namespace: string | null
	name: string
	selection: SelectionSummary
	key: string
	field: DataField
	encoding: DataEncoding
	plaintext: string
}

// saveDataValue patches a single data key in the resource YAML and saves it. It
// loads the current document (optimistic concurrency via UID/resourceVersion),
// sets only the targeted key in the proper field (re-encoding Base64), and saves
// through the same confirmed updateResource path as the YAML editor. It performs
// no decode/convert beyond the targeted key and never touches other fields.
export async function saveDataValue(options: SaveDataValueOptions, signal?: AbortSignal): Promise<void> {
	const document = await getResourceYAML(options.collection, options.namespace, options.name, options.selection.generation, signal)
	const parsed = parseDocument(document.yaml, { uniqueKeys: true })
	if (parsed.errors.length) throw new Error('The loaded YAML is invalid. Reload before editing.')
	const stored = fromPlaintext(options.plaintext, options.encoding)
	if (!parsed.hasIn([options.field])) parsed.setIn([options.field], {})
	parsed.setIn([options.field, options.key], stored)
	const data = parsed.toJS({ maxAliasCount: 50 }) as { kind: string; metadata: { uid: string; resourceVersion: string; name: string; namespace?: string } }
	const yaml = parsed.toString()
	if (new TextEncoder().encode(yaml).length > 2 * 1024 * 1024) throw new Error('YAML exceeds the 2 MiB editor limit.')
	const csrf = await csrfForGeneration(options.selection.generation, signal)
	if (signal?.aborted) return
	await saveResourceYAML(options.collection, options.namespace, options.name, {
		confirmed: true,
		action: 'updateResource',
		consequenceCode: 'UPDATE_RESOURCE',
		target: { clusterProfileId: options.selection.clusterProfileId, context: options.selection.context, namespace: options.namespace ?? '', kind: data.kind, name: options.name },
		expectedGeneration: options.selection.generation,
		expectedUid: data.metadata.uid,
		expectedResourceVersion: data.metadata.resourceVersion,
		yaml,
	}, csrf, signal)
}
