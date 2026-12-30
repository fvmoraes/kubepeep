import { DataTable, type DataTableProps } from '../ui/DataTable'
import { useSelectionBoundKeys } from './useSelectionBoundKeys'
import { BulkSelectionToolbar } from './BulkSelectionToolbar'
import { BulkDeleteButton, WithBulkDelete, type BulkDeleteControl } from './bulkDelete/BulkDeleteButton'
import type { DeleteRow } from './bulkDelete/plan'
import type { ReactNode } from 'react'

type Props<T> = Omit<DataTableProps<T>, 'selectedKeys' | 'onToggleRow' | 'onToggleAll'> & {
  selectionIdentity: readonly unknown[]
  getRowKey: (row: T, index: number) => string
  bulkActions?: (rows: T[], clear: () => void) => ReactNode
  /**
   * Makes the table deletable. It maps a row to the object it stands for, or null
   * when that row cannot be deleted. Whether a delete is allowed, and how much
   * confirmation it needs, is decided by the server.
   */
  deleteRow?: (row: T) => DeleteRow | null
  /** More pages exist than are loaded; the selection never includes them. */
  hasMore?: boolean
}

/** Shared inventory selection. Deletion is opt-in through `deleteRow`. */
export function SelectableResourceTable<T>({ selectionIdentity, selectable = true, bulkActions, deleteRow, hasMore = false, ...props }: Props<T>) {
  const [keys, setKeys] = useSelectionBoundKeys([...selectionIdentity, selectable])
  const selectedRows: T[] = []
  const selected: string[] = []
  props.rows.forEach((row, index) => {
    const key = props.getRowKey(row, index)
    if (keys.has(key)) { selectedRows.push(row); selected.push(key) }
  })
  const deletable = deleteRow ? selectedRows.flatMap(row => { const target = deleteRow(row); return target ? [target] : [] }) : []
  const clear = () => setKeys(new Set())
  const scope = { loaded: props.rows.length, hasMore }
  const render = (bulk?: BulkDeleteControl) => <>
    {selected.length > 0 && selectable ? <BulkSelectionToolbar names={selected} onClear={clear} scope={scope}>
      {bulkActions?.(selectedRows, clear)}
      {bulk ? <BulkDeleteButton bulk={bulk} rows={deletable} scope={scope} /> : null}
    </BulkSelectionToolbar> : null}
    <DataTable {...props} selectable={selectable} selectedKeys={keys}
      onToggleRow={(key, checked) => setKeys((current) => { const next = new Set(current); if (checked) next.add(key); else next.delete(key); return next })}
      onToggleAll={(checked, rows) => setKeys(checked ? new Set(rows.map(props.getRowKey)) : new Set())}
    />
  </>
  // The delete flow wraps the whole table, so its dialogs outlive the selection.
  return deleteRow ? <WithBulkDelete onFinished={operation => { if (operation.succeeded > 0) clear() }}>{bulk => render(bulk)}</WithBulkDelete> : render()
}
