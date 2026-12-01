import type { YAMLDiff } from '../api/types'

export function YamlDiffContent({ diff }: { diff: YAMLDiff }) {
  if (diff.absent) return <p role="status">No last-applied baseline was found.</p>

  return (
    <div
      aria-label="YAML diff against last-applied"
      role="region"
      tabIndex={0}
      className="yaml-document mono max-h-64 overflow-auto whitespace-pre rounded-md border border-kp-overlay-0 bg-kp-crust p-3 text-content"
    >
      {diff.lines.map((line, index) => (
        <div key={`${index}-${line.kind}`} className={line.kind === 'added' ? 'text-kp-green' : line.kind === 'removed' ? 'text-kp-red' : 'text-kp-overlay-text'}>
          {line.kind === 'added' ? '+ ' : line.kind === 'removed' ? '- ' : '  '}{line.text}
        </div>
      ))}
    </div>
  )
}
