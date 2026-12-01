import { APIError, getYAMLDiff, type YAMLDiff } from '../api/client'
import { YamlDiffContent } from './YamlDiffContent'
import { Badge, Button } from './ui'
import { PrismLight as SyntaxHighlighter } from 'react-syntax-highlighter'
import yaml from 'react-syntax-highlighter/dist/esm/languages/prism/yaml'
import vscDarkPlus from 'react-syntax-highlighter/dist/esm/styles/prism/vsc-dark-plus'
import { useEffect, useRef, useState, type ReactNode } from 'react'

SyntaxHighlighter.registerLanguage('yaml', yaml)

const yamlTypography = { fontFamily: 'inherit', fontSize: 'inherit', lineHeight: 'inherit' }

function formatError(error: unknown): string {
  if (error instanceof APIError) return `${error.code}: ${error.message}`
  return error instanceof Error ? error.message : 'The local API could not load this resource.'
}

export interface YamlDiffTarget {
  collection: string
  namespace: string
  name: string
  generation?: string
}

interface YamlViewerProps {
  value?: string
  pending: boolean
  error: unknown
  onLoad: () => void
  diffTarget?: YamlDiffTarget
  actions?: ReactNode
}

type DiffState =
  | { kind: 'idle' }
  | { kind: 'pending' }
  | { kind: 'ready'; diff: YAMLDiff }
  | { kind: 'error'; message: string }

export function YamlViewer({ value, pending, error, onLoad, diffTarget, actions }: YamlViewerProps) {
  const [diffState, setDiffState] = useState<DiffState>({ kind: 'idle' })
  const [wrap, setWrap] = useState(false)
  const [copied, setCopied] = useState(false)
  const diffRequest = useRef<AbortController | null>(null)
  const diffExpanded = diffState.kind !== 'idle'
  useEffect(() => () => diffRequest.current?.abort(), [])

  async function copyDocument() {
    if (value === undefined) return
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 2000)
    } catch {
      setCopied(false)
    }
  }

  function downloadDocument() {
    if (value === undefined) return
    const blob = new Blob([value], { type: 'application/yaml' })
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = 'resource.yaml'
    anchor.click()
    URL.revokeObjectURL(url)
  }

  function closeDiff() {
    diffRequest.current?.abort()
    diffRequest.current = null
    setDiffState({ kind: 'idle' })
  }

  async function toggleDiff() {
    if (diffExpanded) {
      closeDiff()
      return
    }
    if (!diffTarget) return
    const request = new AbortController()
    diffRequest.current = request
    setDiffState({ kind: 'pending' })
    try {
      const diff = await getYAMLDiff(diffTarget.collection, diffTarget.namespace, diffTarget.name, request.signal, diffTarget.generation)
      if (!request.signal.aborted) setDiffState({ kind: 'ready', diff })
    } catch (cause) {
      if (!request.signal.aborted) setDiffState({ kind: 'error', message: formatError(cause) })
    } finally {
      if (diffRequest.current === request) diffRequest.current = null
    }
  }

  return (
    <section className="yaml-viewer mt-3 flex flex-col gap-2 border-t border-kp-overlay-0 pt-3" aria-label="Authorized YAML">
      <div className="flex flex-wrap items-center gap-2"><Button variant="secondary" className="justify-self-start" disabled={pending} onClick={() => { closeDiff(); onLoad() }}>
        {pending ? 'Loading YAML…' : 'Load authorized YAML'}
      </Button>{actions}</div>
      {error ? <p role="alert" className="text-content text-kp-red">{formatError(error)}</p> : null}
      {value !== undefined ? (
        <>
          <div className="yaml-viewer-tools flex flex-wrap items-center gap-2" role="group" aria-label="YAML document tools">
            <Button variant="secondary" onClick={() => setWrap((current) => !current)} aria-pressed={wrap}>{wrap ? 'Unwrap' : 'Wrap'}</Button>
            <Button variant="secondary" onClick={() => void copyDocument()} aria-label="Copy YAML to clipboard">{copied ? 'Copied' : 'Copy'}</Button>
            <Button variant="secondary" onClick={downloadDocument} aria-label="Download YAML">Download</Button>
          </div>
          <div
            aria-label="YAML document"
            tabIndex={0}
            className="yaml-document mono overflow-auto rounded-md border border-kp-overlay-0 bg-kp-crust p-3 text-content"
            role="region"
          >
            <SyntaxHighlighter
              language="yaml"
              PreTag="div"
              style={vscDarkPlus}
              wrapLongLines={wrap}
              codeTagProps={{ style: { ...yamlTypography, overflowWrap: wrap ? 'anywhere' : undefined } }}
              customStyle={{ background: 'transparent', margin: 0, padding: 0, ...yamlTypography }}
            >
              {value}
            </SyntaxHighlighter>
          </div>
        </>
      ) : (
        <p className="text-content text-kp-overlay-text">YAML is fetched only after this explicit action and remains in memory.</p>
      )}
      {diffTarget ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            disabled={value === undefined || pending}
            aria-expanded={diffExpanded}
            onClick={() => void toggleDiff()}
          >
            {diffExpanded ? 'Close diff' : 'Diff vs last-applied'}
          </Button>
          {diffState.kind === 'pending' ? <span role="status" className="text-content text-kp-overlay-text">Computing diff…</span> : null}
          {diffState.kind === 'ready' && diffState.diff.truncated ? <Badge variant="warning">truncated</Badge> : null}
        </div>
      ) : null}
      {diffState.kind === 'error' ? <p role="alert" className="text-content text-kp-red">{diffState.message}</p> : null}
      {diffState.kind === 'ready' ? <YamlDiffContent diff={diffState.diff} /> : null}
    </section>
  )
}
