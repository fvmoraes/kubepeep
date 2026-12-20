import { describe, expect, it, vi, afterEach } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { createElement } from 'react'

import { KubeconfigManager } from './KubeconfigManager'
import type { ClusterProfile } from '../api/client'

// jsdom does not implement the dialog API or the native Escape-to-cancel
// behavior; the polyfill keeps showModal usable and the test dispatches the
// same cancel event real browsers fire on Escape.
if (!HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function showModal() { this.setAttribute('open', '') }
  HTMLDialogElement.prototype.close = function close() { this.removeAttribute('open') }
}

const profile: ClusterProfile = {
  id: 7,
  name: 'staging',
  kubeconfigFiles: [{ position: 0, path: '/fixtures/kube/config', displayPath: '/fixtures/kube/config' }],
} as unknown as ClusterProfile

function renderManager() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(createElement(QueryClientProvider, { client }, createElement(KubeconfigManager, { profiles: [profile], onRemoved: vi.fn() })))
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('kubeconfig manager keyboard flow', () => {
  it('keeps focus inside the dialog when Escape leaves the removal confirmation', async () => {
    // Defect 03 at 0.14.0: Escape on the removal view returned to the list and
    // dropped focus to <body> because the focused Remove button left the DOM.
    renderManager()
    fireEvent.click(screen.getByRole('button', { name: 'Manage kubeconfigs' }))
    const dialog = document.querySelector('dialog.kubeconfig-dialog') as HTMLDialogElement
    const remove = screen.getByRole('button', { name: 'Remove /fixtures/kube/config' })
    expect(document.activeElement).toBe(remove)
    fireEvent.click(remove)
    expect(screen.getByRole('button', { name: 'Remove kubeconfig' })).toBeInTheDocument()
    expect(document.activeElement).toHaveAttribute('data-remove-cancel')

    fireEvent(dialog, new Event('cancel', { bubbles: false, cancelable: true }))

    expect(screen.getByRole('button', { name: 'Remove /fixtures/kube/config' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Remove kubeconfig' })).not.toBeInTheDocument()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Remove /fixtures/kube/config' }))
  })
})
