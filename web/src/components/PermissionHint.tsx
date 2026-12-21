import { useState } from 'react'
import { Link } from 'react-router'

export interface PermissionHintProps {
  verb: string
  resource: string
  apiGroup?: string
  subresource?: string
  namespace?: string | null
  resourceName?: string | null
  scope?: 'namespace' | 'cluster'
}

// Builds the SelfSubjectAccessReview sentence a cluster admin can act on:
// fixed structural fields only, never server messages, tokens or YAML.
export function permissionRequestText({ verb, resource, apiGroup, subresource, namespace, resourceName }: PermissionHintProps) {
  const target = `${apiGroup ? `${apiGroup}/` : ''}${resource}${subresource ? `/${subresource}` : ''}`
  const scopeText = namespace ? `namespace="${namespace}"` : 'cluster-scoped'
  const nameText = resourceName ? ` name="${resourceName}"` : ''
  return `SelfSubjectAccessReview verb="${verb}" resource="${target}" ${scopeText}${nameText}`
}

export function PermissionHint({ verb, resource, apiGroup, subresource, namespace, resourceName, scope = 'namespace' }: PermissionHintProps) {
  const [copied, setCopied] = useState('')
  const target = `${apiGroup ? `${apiGroup}/` : ''}${resource}${subresource ? `/${subresource}` : ''}`
  const search = [verb, target, namespace ?? '', resourceName ?? ''].filter(Boolean).join(' ').trim()
  const text = permissionRequestText({ verb, resource, apiGroup, subresource, namespace, resourceName })
  return (
    <div className="grid gap-1.5 rounded-md border border-kp-red-border bg-kp-red-bg/50 px-3 py-2" role="alert" aria-label="Permission required">
      <p className="m-0 text-content text-kp-red">This identity cannot <strong className="text-kp-text">{verb} {target}</strong> {scope === 'namespace' && namespace ? <>in namespace <strong className="text-kp-text">{namespace}</strong></> : 'for this cluster-scoped resource'}{resourceName ? <> (target {resourceName})</> : null}. Ask whoever manages RBAC for that exact check.</p>
      <div className="flex flex-wrap items-center gap-2">
        <Link className="control text-content text-kp-sky underline-offset-2 hover:underline" to={`/permissions?capabilitySearch=${encodeURIComponent(search)}`}>Review this capability in the permissions matrix</Link>
        <button type="button" className="control text-content text-kp-sky underline-offset-2 hover:underline" onClick={() => {
          void navigator.clipboard?.writeText(text).then(() => {
            setCopied('Request copied')
            window.setTimeout(() => setCopied(''), 4000)
          }).catch(() => setCopied('Copy failed — select the text below manually'))
        }}>Copy permission request</button>
        {copied ? <span role="status" className="text-content text-kp-overlay-text">{copied}</span> : null}
      </div>
      <details className="rounded border border-kp-overlay-0 bg-kp-surface-1 px-2 py-1.5">
        <summary className="cursor-pointer text-content text-kp-subtext">Permission request text</summary>
        <pre className="mono m-0 mt-1 overflow-x-auto text-content text-kp-text">{text}</pre>
      </details>
    </div>
  )
}
