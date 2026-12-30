import { Trash2 } from 'lucide-react'
import type { ReactNode } from 'react'

import type { BulkDeleteOperation } from '../../../api/types'
import { Button } from '../../ui'
import type { DeleteRow, SelectionScope } from './plan'
import { useBulkDelete } from './useBulkDelete'
import { useDeleteSelection } from './useDeleteSelection'

/** The delete flow of one table or page; see useBulkDelete. */
export type BulkDeleteControl = ReturnType<typeof useBulkDelete>

/**
 * Owns the delete flow for a table. The flow lives here, above the selection
 * toolbar, so the progress and the results stay on screen after the selection
 * is cleared. Mount it only where deletion is offered.
 */
export function WithBulkDelete({ onFinished, children }: {
  /** Called when an operation ends; the table clears the objects that were deleted. */
  onFinished?: (operation: BulkDeleteOperation) => void
  children: (bulk: BulkDeleteControl) => ReactNode
}) {
  const bulk = useBulkDelete(useDeleteSelection(), { onFinished })
  return <>{children(bulk)}{bulk.flow}</>
}

/** "Delete selected": previews the selection, then asks for the confirmation the server requires. */
export function BulkDeleteButton({ bulk, rows, scope }: { bulk: BulkDeleteControl; rows: readonly DeleteRow[]; scope?: SelectionScope }) {
  return (
    <Button
      variant="danger"
      disabled={rows.length === 0 || bulk.busy}
      disabledReason={bulk.checking ? 'Checking the selection…' : bulk.busy ? 'A delete is already in progress.' : 'None of the selected rows can be deleted.'}
      onClick={() => void bulk.start([...rows], scope)}
    >
      <Trash2 size={12} aria-hidden="true" /> {bulk.checking ? 'Checking…' : 'Delete selected'}
    </Button>
  )
}
