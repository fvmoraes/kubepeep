import type { EventResource } from '../../api/types'
import { eventTarget } from '../../navigation/events'
import { useResourceWorkspace } from '../workspace/ResourceWorkspaceProvider'
import { TableLink } from './TableLink'
import { useResourceCatalog, type CatalogSelection } from './useResourceCatalog'

export function EventObjectLink({ event, selection }: { event: EventResource; selection?: CatalogSelection | null }) {
  const workspace = useResourceWorkspace()
  const builtin = eventTarget(event)
  const discovery = useResourceCatalog(selection, !builtin)
  const target = builtin ?? eventTarget(event, discovery.data?.resources)
  const label = `${event.objectKind}/${event.objectName}`
  return target ? <TableLink primary={label} aria-label={`Open ${event.objectKind} ${event.objectName}`} onClick={() => workspace.openResource(target)} />
    : <span title={discovery.isFetching || discovery.data?.syncing ? 'Finding this resource…' : 'This object is not available in the resource catalog for this context.'}>{label}</span>
}
