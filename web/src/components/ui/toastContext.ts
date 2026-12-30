import { createContext, useContext } from 'react'

import type { Toast } from './Toast'

export interface ToastContextValue {
  push: (toast: Omit<Toast, 'id'>) => void
  success: (title: string, detail?: string) => void
  error: (title: string, detail?: string) => void
  info: (title: string, detail?: string) => void
  warning: (title: string, detail?: string) => void
}

export const ToastContext = createContext<ToastContextValue | null>(null)

/** The toast API when a provider is mounted, otherwise null. For flows that also report in place. */
export function useOptionalToast(): ToastContextValue | null {
  return useContext(ToastContext)
}
