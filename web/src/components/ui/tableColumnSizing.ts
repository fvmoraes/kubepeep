export const minimumColumnWidth = 48
export const defaultColumnWidth = 120

export function readColumnWidths(header: HTMLTableCellElement): Record<string, number> {
  const cells = header.parentElement?.querySelectorAll<HTMLTableCellElement>('[data-column-key]')
  return Object.fromEntries(Array.from(cells ?? [], cell => [cell.dataset.columnKey!, cell.getBoundingClientRect().width]))
}

export function measureColumnHeader(header: HTMLTableCellElement): number {
  const content = header.firstElementChild?.cloneNode(true) as HTMLElement | undefined
  const container = header.closest('table')?.parentElement
  if (!content || !container) return minimumColumnWidth
  const measurement = document.createElement('div')
  measurement.className = 'table-column-measurement'
  measurement.setAttribute('aria-hidden', 'true')
  measurement.inert = true
  const style = getComputedStyle(header)
  content.style.width = 'max-content'
  content.style.font = style.font
  content.style.letterSpacing = style.letterSpacing
  content.style.textTransform = style.textTransform
  measurement.append(content)
  container.append(measurement)
  const width = content.getBoundingClientRect().width + parseFloat(style.paddingLeft) + parseFloat(style.paddingRight)
  measurement.remove()
  return Math.max(minimumColumnWidth, Math.ceil(width))
}
