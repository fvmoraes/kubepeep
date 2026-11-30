import { useEffect, useLayoutEffect, useRef, type RefObject } from 'react'
import { Compartment, EditorState } from '@codemirror/state'
import { EditorView, highlightSpecialChars, keymap } from '@codemirror/view'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { HighlightStyle, indentOnInput, syntaxHighlighting } from '@codemirror/language'
import { yaml } from '@codemirror/lang-yaml'
import { closeSearchPanel, getSearchQuery, openSearchPanel, search, searchKeymap, SearchQuery, setSearchQuery } from '@codemirror/search'
import { tags } from '@lezer/highlight'
import { Button } from './ui'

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
  '.cm-scroller': { overflow: 'auto', fontFamily: 'var(--font-mono)', fontSize: 'var(--text-content)', lineHeight: '1.6' },
  '.cm-content': { padding: '16px 0', caretColor: 'var(--color-kp-text)' },
  '.cm-line': { padding: '0 16px' },
  '&.cm-focused': { outline: 'none' },
  '&.cm-focused .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': { backgroundColor: '#61508080' },
  '.cm-panels': { backgroundColor: 'var(--color-kp-surface-0)', color: 'inherit', borderColor: 'var(--color-kp-overlay-1)' },
  '.cm-panel.cm-search': { padding: '4px 24px 4px 8px', fontSize: 'var(--text-content)' },
  '.cm-search .cm-textfield': { maxWidth: '100%', color: 'inherit', backgroundColor: 'var(--color-kp-base)', borderColor: 'var(--color-kp-overlay-1)', borderRadius: 'var(--radius-sm)' },
  '.cm-search .cm-button': { color: 'inherit', backgroundImage: 'none', backgroundColor: 'var(--color-kp-surface-1)', borderColor: 'var(--color-kp-overlay-1)', borderRadius: 'var(--radius-sm)' },
  '.cm-search .cm-button:hover': { backgroundColor: 'var(--color-kp-surface-2)' },
  '.cm-searchMatch': { backgroundColor: 'var(--color-kp-accent-border)' },
  '.cm-searchMatch.cm-searchMatch-selected': { outline: '1px solid var(--color-kp-mauve)' },
}, { dark: true })

function openFind(view: EditorView | null, replace = false) {
  if (!view || (replace && view.state.readOnly)) return
  openSearchPanel(view)
  if (replace && getSearchQuery(view.state).search) {
    const field = view.dom.querySelector<HTMLInputElement>('.cm-search input[name="replace"]')
    field?.focus({ preventScroll: true })
    field?.select()
  }
}

/** A viewport-rendered editor; documents stay in memory and are never reformatted. */
export function YamlCodeEditor({ id, value, disabled = false, onChange, describedBy, initialSearch = '', onSearchChange, shortcutScope, shortcutsEnabled = true }: {
  id: string; value: string; disabled?: boolean; onChange: (value: string) => void; describedBy?: string
  initialSearch?: string; onSearchChange?: (search: string) => void; shortcutScope?: RefObject<HTMLElement | null>; shortcutsEnabled?: boolean
}) {
  const root = useRef<HTMLDivElement>(null)
  const host = useRef<HTMLDivElement>(null)
  const editor = useRef<EditorView | null>(null)
  const callbacks = useRef({ onChange, onSearchChange })
  const editable = useRef(new Compartment())
  const attributes = useRef(new Compartment())
  // Keep callbacks current without recreating the editor, losing selection or undo.
  useLayoutEffect(() => { callbacks.current = { onChange, onSearchChange } }, [onChange, onSearchChange])
  useEffect(() => {
    const view = new EditorView({ parent: host.current!, state: EditorState.create({ doc: value, extensions: [
      yaml(), syntaxHighlighting(colors), theme, history(), highlightSpecialChars(), indentOnInput(),
      search({ top: true }), EditorState.phrases.of({
        Find: 'Find in YAML', Replace: 'Replace with', next: 'Next', previous: 'Previous', all: 'Select all',
        'match case': 'Match case', regexp: 'Regular expression', 'by word': 'Whole words',
        replace: 'Replace', 'replace all': 'Replace all', close: 'Close find and replace',
      }),
      keymap.of([...searchKeymap, ...defaultKeymap, ...historyKeymap]), EditorState.tabSize.of(2), EditorState.lineSeparator.of(value.includes('\r\n') ? '\r\n' : '\n'),
      editable.current.of(EditorState.readOnly.of(disabled)),
      attributes.current.of(EditorView.contentAttributes.of({ id, 'aria-labelledby': `${id}-label`, 'aria-describedby': describedBy ?? '', 'aria-multiline': 'true', spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off' })),
      EditorView.updateListener.of(update => {
        if (update.docChanged) callbacks.current.onChange(update.state.sliceDoc())
        const searchText = getSearchQuery(update.state).search
        if (searchText !== getSearchQuery(update.startState).search) callbacks.current.onSearchChange?.(searchText)
      }),
    ] }) })
    editor.current = view
    if (initialSearch) {
      view.dispatch({ effects: setSearchQuery.of(new SearchQuery({ search: initialSearch })) })
      openSearchPanel(view)
    } else {
      view.focus()
    }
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
    if (view.state.readOnly !== disabled) closeSearchPanel(view)
    view.dispatch({ effects: [editable.current.reconfigure(EditorState.readOnly.of(disabled)), attributes.current.reconfigure(EditorView.contentAttributes.of({ id, 'aria-labelledby': `${id}-label`, 'aria-describedby': describedBy ?? '', 'aria-multiline': 'true', 'aria-readonly': String(disabled), spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off' }))] })
  }, [disabled, describedBy, id])

  useEffect(() => {
    const scope = shortcutScope?.current ?? root.current
    if (!scope || !shortcutsEnabled) return
    function handleSearchShortcut(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey || event.ctrlKey === event.metaKey) return
      const key = event.key.toLowerCase()
      const replace = event.ctrlKey && key === 'h'
      if (key !== 'f' && !replace) return
      event.preventDefault()
      event.stopPropagation()
      openFind(editor.current, replace)
    }
    scope.addEventListener('keydown', handleSearchShortcut, true)
    return () => scope.removeEventListener('keydown', handleSearchShortcut, true)
  }, [shortcutScope, shortcutsEnabled])

  return <div ref={root} className="yaml-editor flex flex-col">
    <div className="flex shrink-0 flex-wrap gap-2 border-b border-kp-overlay-1 bg-kp-surface-0 px-2 py-1" role="group" aria-label="YAML editing tools">
      <Button variant="secondary" title="Find in YAML (Ctrl+F)" aria-keyshortcuts="Control+F Meta+F" onClick={() => openFind(editor.current)}>Find</Button>
      <Button variant="secondary" title="Replace text in YAML (Ctrl+H)" aria-keyshortcuts="Control+H" disabled={disabled} onClick={() => openFind(editor.current, true)}>Replace</Button>
    </div>
    <div className="min-h-0 flex-1" ref={host} />
  </div>
}
