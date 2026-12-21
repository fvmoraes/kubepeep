import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { FolderCog, Trash2 } from 'lucide-react'
import { useMutation, useQueryClient } from '@tanstack/react-query'

import { APIError, getSession, removeKubeconfig, type ClusterProfile } from '../api/client'
import { Button } from './ui'

interface Props {
  profiles: ClusterProfile[]
  activeProfileId?: number
  onRemoved: (id: number) => void
}

interface RemovalTarget {
  profileId: number
  position: number
  label: string
}

export function KubeconfigManager(props: Props) {
  const [open, setOpen] = useState(false)
  const label = 'Manage kubeconfigs'
  return <>
    <Button variant="ghost" aria-label={label} title={label} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}><FolderCog size={15} aria-hidden="true" /></Button>
    {open ? <KubeconfigDialog {...props} onClose={() => setOpen(false)} /> : null}
  </>
}

function KubeconfigDialog({ profiles, activeProfileId, onRemoved, onClose }: Props & { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [target, setTarget] = useState<RemovalTarget | null>(null)
  const queryClient = useQueryClient()
  const removal = useMutation({
    mutationFn: async ({ profileId, position }: RemovalTarget) => {
      const session = await getSession()
      await removeKubeconfig(profileId, session.generation, session.csrfToken, position)
    },
    onSuccess: async (_, removed) => {
      onRemoved(removed.profileId)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['cluster-profiles'], exact: true }),
        queryClient.invalidateQueries({ queryKey: ['local-status'], exact: true }),
        queryClient.invalidateQueries({ queryKey: ['contexts'] }),
      ])
      setTarget(null)
    },
  })

  useEffect(() => {
    const node = dialog.current!
    node.showModal()
    return () => node.close()
  }, [])
  useEffect(() => {
    if (target) dialog.current?.querySelector<HTMLButtonElement>('[data-remove-cancel]')?.focus()
    // Defect 03: leaving the removal view must not strand focus on the button
    // that just left the DOM; send it to the first list action instead.
    else dialog.current?.querySelector<HTMLButtonElement>('[data-kubeconfig-remove]')?.focus()
  }, [target])

  function goBack() {
    removal.reset()
    setTarget(null)
  }

  return createPortal(<dialog ref={dialog} className="kubeconfig-dialog" aria-labelledby="kubeconfig-manager-title" onCancel={(event) => {
    event.preventDefault()
    if (removal.isPending) return
    if (target) goBack()
    else onClose()
  }}>
    <section className="grid gap-3">
      <h2 id="kubeconfig-manager-title" className="m-0 text-title">{target ? 'Remove kubeconfig?' : 'Manage kubeconfigs'}</h2>
      {target ? <>
        <p className="m-0 break-all text-content font-bold text-kp-text">{target.label}</p>
        <p className="m-0 text-content text-kp-subtext">KubePeep removes this reference from every source that uses it. The file stays on disk and you can add it again later.</p>
        <p className="m-0 text-content text-kp-subtext">An active Kubernetes context using this file will close. The rest of its files will remain available.</p>
        {removal.isError ? <p role="alert" className="m-0 text-content text-kp-red">{removal.error instanceof APIError ? removal.error.message : 'Could not remove the kubeconfig. Try again.'}</p> : null}
        <div className="flex justify-end gap-2">
          <Button data-remove-cancel variant="secondary" disabled={removal.isPending} onClick={goBack}>Cancel</Button>
          <Button variant="danger" disabled={removal.isPending} onClick={() => removal.mutate(target)}>{removal.isPending ? 'Removing…' : 'Remove kubeconfig'}</Button>
        </div>
      </> : <>
        {profiles.length > 0 ? <ul className="m-0 grid max-h-64 list-none divide-y divide-kp-overlay-0 overflow-auto rounded-md border border-kp-overlay-0 p-0">
          {profiles.flatMap((profile) => profile.kubeconfigFiles.map((file) => (
            <li key={`${profile.id}/${file.position}`} className="flex items-center justify-between gap-2 p-2">
              <span className="min-w-0 break-all text-content text-kp-text">
                {file.displayPath}
                {profile.kubeconfigFiles.length > 1 ? <small className="block text-kp-subtext">{profile.name}</small> : null}
                {activeProfileId === profile.id ? <small className="block text-kp-subtext">Active source</small> : null}
              </span>
              <Button className="shrink-0" variant="ghost" aria-label={`Remove ${file.displayPath}`} title="Remove this kubeconfig file" onClick={() => setTarget({ profileId: profile.id, position: file.position, label: file.displayPath })} data-kubeconfig-remove><Trash2 size={15} aria-hidden="true" /></Button>
            </li>
          )))}
        </ul> : <p className="m-0 text-content text-kp-subtext">No kubeconfigs are listed.</p>}
        <div className="flex justify-end"><Button variant="secondary" onClick={onClose}>Close</Button></div>
      </>}
    </section>
  </dialog>, document.body)
}
