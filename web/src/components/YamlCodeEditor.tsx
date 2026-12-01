import { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { Compartment, EditorState } from '@codemirror/state'
import { drawSelection, EditorView, highlightSpecialChars, keymap, type Command } from '@codemirror/view'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { HighlightStyle, indentOnInput, syntaxHighlighting } from '@codemirror/language'
import { yaml } from '@codemirror/lang-yaml'
import { closeSearchPanel, findNext, findPrevious, getSearchQuery, openSearchPanel, replaceAll, replaceNext, search, searchKeymap, SearchQuery, selectMatches, setSearchQuery } from '@codemirror/search'
import { tags } from '@lezer/highlight'
import { Replace, X } from 'lucide-react'
import { Button, Input } from './ui'

const colors = HighlightStyle.define([
  { tag: tags.propertyName, color: '#ce9178' },
  { tag: [tags.string, tags.special(tags.string)], color: '#ce9178' },
  { tag: [tags.bool, tags.null, tags.keyword], color: '#569cd6' },
  { tag: tags.number, color: '#b5cea8' },
  { tag: tags.comment, color: '#6a9955' },
  { tag: tags.content, color: '#569cd6' },
  { tag: [tags.atom, tags.labelName], color: '#9cdcfe' },
  { tag: [tags.punctuation, tags.operator], color: '#d4d4d4' },
])
const theme = EditorView.theme({
  '&': { height: '100%', color: 'var(--color-kp-text)', backgroundColor: 'var(--color-kp-crust)' },
  '.cm-scroller': { overflow: 'auto', fontFamily: 'var(--font-mono)', fontSize: 'var(--text-content)', lineHeight: 'var(--text-content--line-height)' },
  '.cm-content': { padding: '12px 0', caretColor: 'var(--color-kp-text)' },
  '.cm-line': { padding: '0 12px' },
  '&.cm-focused': { outline: 'none' },
  '&.cm-focused .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': { backgroundColor: 'var(--color-kp-selection)' },
  '.cm-panels': { backgroundColor: 'var(--color-kp-surface-0)', color: 'inherit', borderColor: 'var(--color-kp-overlay-1)' },
  '.cm-searchMatch': { backgroundColor: 'var(--color-kp-accent-border)' },
  '.cm-searchMatch.cm-searchMatch-selected': { outline: '1px solid var(--color-kp-mauve)' },
}, { dark: true })

const editorSearchKeymap = searchKeymap.filter(({ run }) => run !== openSearchPanel && run !== closeSearchPanel)

function focusInput(input: HTMLInputElement | null) {
  input?.focus({ preventScroll: true })
  input?.select()
}

function replaceCurrent(view: EditorView) {
  const { from, to } = view.state.selection.main
  const match = getSearchQuery(view.state).getCursor(view.state, from, to).next()
  if ((match.done || match.value.from !== from || match.value.to !== to) && !findNext(view)) return false
  return replaceNext(view)
}

function YamlSearchBar({ editor, scope, disabled, enabled, initialSearch, onSearchChange }: {
  editor: RefObject<EditorView | null>
  scope: RefObject<HTMLElement | null>
  disabled: boolean
  enabled: boolean
  initialSearch: string
  onSearchChange?: (search: string) => void
}) {
  const [mode, setMode] = useState<'find' | 'replace' | null>(initialSearch ? 'find' : null)
  const [term, setTerm] = useState(initialSearch)
  const [replacement, setReplacement] = useState('')
  const [feedback, setFeedback] = useState('')
  const findInput = useRef<HTMLInputElement>(null)
  const replaceInput = useRef<HTMLInputElement>(null)
  const focusReplacement = useRef(false)
  const showReplace = mode === 'replace' && !disabled

  const attachReplaceInput = useCallback((input: HTMLInputElement | null) => {
    replaceInput.current = input
    if (input && focusReplacement.current) {
      focusReplacement.current = false
      focusInput(input)
    }
  }, [])

  useLayoutEffect(() => {
    const view = editor.current
    if (!view) return
    const query = new SearchQuery({ search: mode ? term : '', replace: replacement, literal: true })
    if (!query.eq(getSearchQuery(view.state))) view.dispatch({ effects: setSearchQuery.of(query) })
  }, [editor, mode, replacement, term])

  function closeSearch() {
    setMode(null)
    setFeedback('')
    editor.current?.focus()
  }

  function openFind() {
    setMode('find')
    focusInput(findInput.current)
  }

  function openReplace() {
    if (disabled) return
    setMode('replace')
    if (!term) focusInput(findInput.current)
    else if (replaceInput.current) focusInput(replaceInput.current)
    else focusReplacement.current = true
  }

  const onShortcut = useEffectEvent((event: KeyboardEvent) => {
    if (event.defaultPrevented || event.isComposing) return
    const key = event.key.toLowerCase()
    const escape = key === 'escape' && mode && editor.current?.dom.contains(event.target as Node)
    const singleModifier = event.ctrlKey !== event.metaKey && !event.altKey && !event.shiftKey
    const find = singleModifier && key === 'f'
    const replace = singleModifier && event.ctrlKey && key === 'h' && !disabled
    if (!escape && !find && !replace) return
    event.preventDefault()
    event.stopPropagation()
    if (escape) closeSearch()
    else if (replace) openReplace()
    else openFind()
  })

  useEffect(() => {
    const target = scope.current
    if (!target || !enabled) return
    const handleKeyDown = (event: KeyboardEvent) => onShortcut(event)
    target.addEventListener('keydown', handleKeyDown, true)
    return () => target.removeEventListener('keydown', handleKeyDown, true)
  }, [enabled, scope])

  function run(command: Command) {
    const view = editor.current
    if (!view) return
    const query = getSearchQuery(view.state)
    if (!query.valid) return
    if (command(view)) {
      setFeedback('')
      if (command === selectMatches) view.focus()
      return
    }
    const tooMany = command === selectMatches && !query.getCursor(view.state).next().done
    setFeedback(tooMany ? 'Too many matches to select at once.' : 'No matches.')
  }

  return (
    <div className="grid gap-1 px-2 py-1" role="search" aria-label="Find and replace in YAML">
      <div className="flex min-w-0 flex-wrap items-center gap-1">
        <Input
          ref={findInput} className="yaml-search-input" aria-label="Find in YAML" aria-keyshortcuts="Control+F Meta+F"
          placeholder="Ctrl+F / Ctrl+H" value={term} autoComplete="off" spellCheck={false}
          onFocus={() => setMode((current) => current ?? 'find')}
          onChange={(event) => { setTerm(event.target.value); setFeedback(''); onSearchChange?.(event.target.value) }}
          onKeyDown={(event) => {
            if (event.key !== 'Enter' || event.nativeEvent.isComposing) return
            event.preventDefault()
            run(event.shiftKey ? findPrevious : findNext)
          }}
        />
        <Button variant="icon" aria-label={showReplace ? 'Hide replace' : 'Show replace'} title={showReplace ? 'Hide replace' : 'Show replace (Ctrl+H)'} aria-keyshortcuts={showReplace ? undefined : 'Control+H'} aria-expanded={showReplace} disabled={disabled} onClick={showReplace ? openFind : openReplace}>
          <Replace size={14} aria-hidden="true" />
        </Button>
        {mode ? <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Find actions">
          <Button variant="secondary" disabled={!term} onClick={() => run(findNext)}>Next</Button>
          <Button variant="secondary" disabled={!term} onClick={() => run(findPrevious)}>Previous</Button>
          <Button variant="secondary" disabled={!term} onClick={() => run(selectMatches)}>Select all</Button>
          <Button variant="icon" aria-label="Close find and replace" title="Close find and replace (Esc)" onClick={closeSearch}>
            <X size={14} aria-hidden="true" />
          </Button>
        </div> : null}
      </div>
      {showReplace ? <div className="flex min-w-0 flex-wrap items-center gap-1" role="group" aria-label="Replace actions">
        <Input ref={attachReplaceInput} className="yaml-search-input" aria-label="Replace with" placeholder="Replace with" value={replacement} autoComplete="off" spellCheck={false} onChange={(event) => setReplacement(event.target.value)} />
        <Button variant="secondary" disabled={!term} onClick={() => run(replaceCurrent)}>Replace</Button>
        <Button variant="secondary" disabled={!term} onClick={() => run(replaceAll)}>Replace all</Button>
      </div> : null}
      {feedback ? <small className="text-content text-kp-overlay-text" role="status">{feedback}</small> : null}
    </div>
  )
}

/** A viewport-rendered editor; documents stay in memory and are never reformatted. */
export function YamlCodeEditor({ id, value, disabled = false, onChange, describedBy, initialSearch = '', onSearchChange, shortcutScope, shortcutsEnabled = true }: {
  id: string; value: string; disabled?: boolean; onChange: (value: string) => void; describedBy?: string
  initialSearch?: string; onSearchChange?: (search: string) => void; shortcutScope?: RefObject<HTMLElement | null>; shortcutsEnabled?: boolean
}) {
  const root = useRef<HTMLDivElement>(null)
  const host = useRef<HTMLDivElement>(null)
  const editor = useRef<EditorView | null>(null)
  const [searchPanel] = useState(() => document.createElement('div'))
  const onDocumentChange = useRef(onChange)
  const editable = useRef(new Compartment())
  const attributes = useRef(new Compartment())
  // Keep callbacks current without recreating the editor, losing selection or undo.
  useLayoutEffect(() => { onDocumentChange.current = onChange }, [onChange])
  useEffect(() => {
    const view = new EditorView({ parent: host.current!, state: EditorState.create({ doc: value, extensions: [
      yaml(), syntaxHighlighting(colors), theme, history(), highlightSpecialChars(), indentOnInput(), drawSelection(),
      search({ top: true, literal: true, createPanel: () => ({ dom: searchPanel, top: true }) }),
      keymap.of([...editorSearchKeymap, ...defaultKeymap, ...historyKeymap]), EditorState.allowMultipleSelections.of(true),
      EditorState.tabSize.of(2), EditorState.lineSeparator.of(value.includes('\r\n') ? '\r\n' : '\n'),
      editable.current.of(EditorState.readOnly.of(disabled)),
      attributes.current.of(EditorView.contentAttributes.of({ id, 'aria-labelledby': `${id}-label`, 'aria-describedby': describedBy ?? '', 'aria-multiline': 'true', spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off' })),
      EditorView.updateListener.of(update => {
        if (update.docChanged) onDocumentChange.current(update.state.sliceDoc())
      }),
    ] }) })
    editor.current = view
    openSearchPanel(view)
    if (initialSearch) view.dispatch({ effects: setSearchQuery.of(new SearchQuery({ search: initialSearch, literal: true })) })
    view.focus()
    return () => { editor.current = null; view.destroy() }
    // Initial content is synchronized below; editing must preserve undo history.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => {
    const view = editor.current
    if (view && view.state.sliceDoc() !== value) view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: value } })
  }, [value])
  useEffect(() => {
    const view = editor.current
    if (!view) return
    view.dispatch({ effects: [editable.current.reconfigure(EditorState.readOnly.of(disabled)), attributes.current.reconfigure(EditorView.contentAttributes.of({ id, 'aria-labelledby': `${id}-label`, 'aria-describedby': describedBy ?? '', 'aria-multiline': 'true', 'aria-readonly': String(disabled), spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off' }))] })
  }, [disabled, describedBy, id])

  return <div ref={root} className="yaml-editor isolate flex flex-col">
    <div className="min-h-0 flex-1" ref={host} />
    {createPortal(<YamlSearchBar editor={editor} scope={shortcutScope ?? root} disabled={disabled} enabled={shortcutsEnabled} initialSearch={initialSearch} onSearchChange={onSearchChange} />, searchPanel)}
  </div>
}
