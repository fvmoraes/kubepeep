import { useEffect, useState } from 'react'
import { Copy } from 'lucide-react'

import { Button } from './Button'

export function CopyValueButton({ label, value }: { label: string; value: string }) {
  const [status, setStatus] = useState<'copied' | 'failed'>()

  useEffect(() => {
    if (!status) return
    const timeout = window.setTimeout(() => setStatus(undefined), 2000)
    return () => window.clearTimeout(timeout)
  }, [status])

  async function copyValue() {
    try {
      const nativeCopy = window.runtime?.ClipboardSetText?.(value)
      if (!nativeCopy || !await nativeCopy.catch(() => false)) {
        await navigator.clipboard.writeText(value)
      }
      setStatus('copied')
    } catch {
      setStatus('failed')
    }
  }

  return (
    <>
      <Button variant="ghost" className="shrink-0" onClick={copyValue}>
        <Copy size={12} aria-hidden="true" />
        {status === 'copied' ? 'Copied' : status === 'failed' ? 'Copy failed' : label}
      </Button>
      <span className="sr-only" aria-live="polite" aria-atomic="true">
        {status === 'copied' ? 'Copied to clipboard.' : status === 'failed' ? 'Could not copy to clipboard.' : null}
      </span>
    </>
  )
}
