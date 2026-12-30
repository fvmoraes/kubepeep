import { TableMenu } from '../ui/TableMenu'
import { CopyValueButton } from '../ui/CopyValueButton'
import { emptyValue } from '../../navigation/networkColumns'

/**
 * A table cell holding a list of values (hosts, addresses, ports, endpoints).
 * The first few values are shown inline on one line, so rows keep their height.
 * When there are more, or a value is long enough to be cut off, a small control
 * opens the complete list. It works with keyboard and touch, which a hover
 * tooltip does not.
 */
export function ExpandableValues({ values, label, visible = 2, note, secondary }: {
  values: readonly string[]
  /** Accessible name for the control, for example "All hosts of web". */
  label: string
  /** Inline values before the rest moves behind the control. */
  visible?: number
  /** Shown under the full list, for example that the server bounded it. */
  note?: string
  /** A second group (for example external addresses) shown after a separator. */
  secondary?: readonly string[]
}) {
  const all = [...values, ...(secondary ?? [])]
  if (all.length === 0) return <>{emptyValue}</>
  const shown = values.length > 0 ? values.slice(0, visible) : (secondary ?? []).slice(0, visible)
  const hidden = all.length - shown.length
  const long = all.some(value => value.length > 40)
  const inline = shown.join(', ')
  if (hidden <= 0 && !long) return <>{inline}</>
  return <>
    <span>{inline}</span>
    <TableMenu label={label} triggerClassName="table-menu-trigger--text" icon={<span aria-hidden="true">{hidden > 0 ? `+${hidden}` : '…'}</span>}>
      <strong className="px-1.5 text-column text-kp-text">{label}</strong>
      <ul className="table-menu-values-list">
        {values.map(value => <li key={`v:${value}`}>{value}</li>)}
        {secondary?.length ? <li className="mt-1 text-kp-overlay-text" aria-hidden="true">External</li> : null}
        {secondary?.map(value => <li key={`s:${value}`}>{value}</li>)}
      </ul>
      {note ? <p className="m-0 px-1.5 text-column text-kp-yellow" role="note">{note}</p> : null}
      <CopyValueButton label="Copy all" value={all.join('\n')} />
    </TableMenu>
  </>
}
