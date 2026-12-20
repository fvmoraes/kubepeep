import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Button } from './ui'
import { supportReport } from './supportSnapshot'

export function SupportReport() {
  const client = useQueryClient()
  const [preview, setPreview] = useState('')
  const [message, setMessage] = useState('')
  async function copy() {
    try {
      await navigator.clipboard.writeText(preview)
      setMessage('Report copied.')
    } catch {
      setMessage('Clipboard unavailable. Select the preview and copy it manually.')
    }
  }
  return <section aria-labelledby="support-title" className="grid justify-items-start gap-3 rounded-xl border border-kp-overlay-0 bg-kp-surface-0 p-4">
    <h2 id="support-title" className="text-heading text-kp-text">Support report</h2>
    <p className="text-content text-kp-overlay-text">Review a snapshot of cached diagnostics before sharing. Missing data appears as unknown or null. Nothing is sent automatically.</p>
    {preview ? <>
      <pre aria-label="Support report preview" className="w-full whitespace-pre-wrap break-all rounded-lg bg-kp-surface-1 p-3 text-content">{preview}</pre>
      <div className="flex gap-2">
        <Button onClick={copy}>Copy report</Button>
        <Button variant="secondary" onClick={() => { setPreview(''); setMessage('') }}>Close preview</Button>
      </div>
      <p role="status">{message}</p>
    </> : <Button variant="secondary" onClick={() => setPreview(supportReport(client))}>Preview report</Button>}
  </section>
}
