import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { getPermissions } from '../../api/client'
import type { ConfigMapDetail, SelectionSummary } from '../../api/types'
import { Button } from '../ui'
import { errorMessage } from '../resource/errors'
import { decodeBase64Utf8, saveDataValue, toPlaintext, type DataEncoding, type DataField } from './dataValue'

type Entry = ConfigMapDetail['entries'][number]

export interface EditableDataEntriesProps {
	entries: Entry[]
	collection: string
	namespace: string | null
	name: string
	selection: SelectionSummary
	empty?: string
	onChanged?: () => void
}

// EditableDataEntries renders each data key with inline Decode/Edit/Rollback.
// Editing is gated by the same yaml.{collection}.update permission as the YAML
// editor; without it the values stay read-only. Base64 values are decoded to
// plaintext for editing and re-encoded on save; UTF-8 text is edited as-is.
export function EditableDataEntries({ entries, collection, namespace, name, selection, empty = 'No data entries.', onChanged }: EditableDataEntriesProps) {
	const capability = `yaml.${collection}.update`
	const permissions = useQuery({
		queryKey: ['data-permissions', selection.generation, collection, namespace, name],
		queryFn: ({ signal }) => getPermissions({ namespaces: namespace ? [namespace] : undefined, resourceNames: [name], capabilityIds: [capability], refresh: true }, signal, selection.generation),
		staleTime: 15_000,
	})
	const canEdit = !permissions.isError && permissions.data?.generation === selection.generation && (permissions.data?.decisions.some(item => item.capabilityId === capability && (item.namespace ?? '') === (namespace ?? '') && item.resourceName === name && item.decision === 'allowed') ?? false)
	if (!entries.length) return <p className="text-content text-kp-overlay-text">{empty}</p>
	return <div className="grid min-w-0 gap-2">
		{entries.map(entry => <DataValueEditor key={entry.key} entry={entry} canEdit={canEdit} collection={collection} namespace={namespace} name={name} selection={selection} onChanged={onChanged} />)}
	</div>
}

interface DataValueEditorProps {
	entry: Entry
	canEdit: boolean
	collection: string
	namespace: string | null
	name: string
	selection: SelectionSummary
	onChanged?: () => void
}

function DataValueEditor({ entry, canEdit, collection, namespace, name, selection, onChanged }: DataValueEditorProps) {
	const [decoded, setDecoded] = useState(false)
	const [editing, setEditing] = useState(false)
	const [draft, setDraft] = useState('')
	const [pending, setPending] = useState(false)
	const [error, setError] = useState<unknown>(null)
	// lastEdit tracks a manual user edit so Rollback last value appears only for
	// the user's own change (never before any edit). previous = stored value
	// before the edit. It is cleared on rollback and when a new edit starts.
	const [lastEdit, setLastEdit] = useState<{ previous: string } | null>(null)

	const isBase64 = entry.encoding === 'base64'
	const field: DataField = entry.field ?? 'data'
	const decodedView = isBase64 ? decodeBase64Utf8(entry.value) : { text: entry.value, validUtf8: true }
	const displayValue = decoded ? decodedView.text : entry.value
	const editableAsText = !isBase64 || decodedView.validUtf8
	const showRollback = lastEdit !== null

	function startEdit() {
		setDraft(toPlaintext(entry.value, entry.encoding as DataEncoding))
		setEditing(true)
		setError(null)
	}

	async function persist(plaintext: string, previous: string | null) {
		setPending(true); setError(null)
		try {
			await saveDataValue({ collection, namespace, name, selection, key: entry.key, field, encoding: entry.encoding as DataEncoding, plaintext })
			setLastEdit(previous === null ? null : { previous })
			setEditing(false); setDecoded(false)
			onChanged?.()
		} catch (cause) {
			setError(cause)
		} finally {
			setPending(false)
		}
	}

	return <details className="min-w-0 rounded-lg border border-kp-overlay-0 bg-kp-surface-1" open={editing || undefined}>
		<summary className="cursor-pointer break-all px-3 py-2 text-content text-kp-sky">{entry.key} · {entry.field ? `${entry.field} · ` : ''}{isBase64 ? 'Base64 · encoded value' : 'UTF-8 · text'}{entry.truncated ? ' · truncated' : ''}</summary>
		<div className="grid gap-2 border-t border-kp-overlay-0 p-3">
			{!editing ? <>
				<pre className="m-0 max-h-80 overflow-auto whitespace-pre-wrap text-content text-kp-subtext [overflow-wrap:anywhere]">{displayValue}</pre>
				<div className="flex flex-wrap gap-2">
					{isBase64 ? <Button variant="ghost" onClick={() => setDecoded(value => !value)}>{decoded ? 'Show encoded' : 'Decode'}</Button> : null}
					{canEdit && editableAsText ? <Button variant="secondary" disabled={pending} onClick={startEdit}>Edit value</Button> : null}
					{canEdit && !editableAsText ? <span className="text-content text-kp-overlay-text">Binary value (not UTF-8 text) · edit via YAML.</span> : null}
					{showRollback ? <Button variant="warning" disabled={pending} onClick={() => void persist(toPlaintext(lastEdit!.previous, entry.encoding as DataEncoding), null)}>Rollback last value</Button> : null}
				</div>
				{decoded && isBase64 && !decodedView.validUtf8 ? <p className="m-0 text-content text-kp-yellow" role="note">Decoded bytes are not valid UTF-8 text; shown with replacement characters.</p> : null}
			</> : <>
				<label className="grid gap-1">
					<span className="text-column uppercase tracking-wider text-kp-overlay-text">{entry.key} · {isBase64 ? 'editing decoded text (re-encoded on save)' : 'editing text'}</span>
					<textarea
						className="min-h-32 w-full rounded-md border border-kp-overlay-0 bg-kp-crust p-2.5 font-mono text-content text-kp-text focus:border-kp-mauve focus:outline-none focus-visible:ring-2 focus-visible:ring-kp-mauve"
						value={draft}
						disabled={pending}
						onChange={event => setDraft(event.target.value)}
						autoComplete="off"
						spellCheck={false}
					/>
				</label>
				<div className="flex flex-wrap gap-2">
					<Button disabled={pending} onClick={() => void persist(draft, entry.value)}>{pending ? 'Saving…' : 'Save value'}</Button>
					<Button variant="secondary" disabled={pending} onClick={() => { setEditing(false); setDraft(''); setError(null) }}>Cancel</Button>
				</div>
			</>}
			{error ? <p role="alert" className="m-0 text-content text-kp-red">{errorMessage(error)}</p> : null}
		</div>
	</details>
}
