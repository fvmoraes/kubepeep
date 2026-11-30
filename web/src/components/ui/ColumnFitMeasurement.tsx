import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'

const batchSize = 128

interface ColumnFitMeasurementProps<T> {
  rows: T[]
  renderCell: (row: T, index: number) => ReactNode
  headerWidth: number
  cellPadding: string
  onMeasure: (width: number) => void
}

/** Measure real cell renderers one column at a time within a fixed DOM budget. */
export function ColumnFitMeasurement<T>({ rows, renderCell, headerWidth, cellPadding, onMeasure }: ColumnFitMeasurementProps<T>) {
  const table = useRef<HTMLTableElement>(null)
  const widest = useRef(headerWidth)
  const [offset, setOffset] = useState(0)
  const nextOffset = Math.min(offset + batchSize, rows.length)

  useLayoutEffect(() => {
    widest.current = Math.max(widest.current, table.current?.getBoundingClientRect().width ?? 0)
    const frame = requestAnimationFrame(() => {
      if (nextOffset < rows.length) setOffset(nextOffset)
      else onMeasure(Math.ceil(widest.current))
    })
    return () => cancelAnimationFrame(frame)
  }, [nextOffset, onMeasure, rows.length])

  return <div className="table-column-measurement" aria-hidden="true" inert>
    <table ref={table} className="w-max border-collapse text-content">
      <tbody>{rows.slice(offset, nextOffset).map((row, index) => <tr key={offset + index}>
        <td className={`${cellPadding} align-middle text-kp-subtext`}>
          <div className="table-cell-content">{renderCell(row, offset + index)}</div>
        </td>
      </tr>)}</tbody>
    </table>
  </div>
}
