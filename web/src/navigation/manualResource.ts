import type { DynamicResource } from '../api/types'

/**
 * Manual registration of a custom resource by Group, Version and Resource
 * (GVR). It needs no discovery at all: the identity is validated with the same
 * rules the backend applies to every pinned view, and the cluster is asked
 * about it only when the list is opened.
 */
export interface ManualResourceInput {
  group: string
  version: string
  resource: string
  kind: string
  scope: 'namespaced' | 'cluster'
}

export type ManualResourceErrors = Partial<Record<'group' | 'version' | 'resource' | 'kind', string>>

const segment = /^[a-z][a-z0-9-]{0,62}$/
const group = /^[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$/
const kind = /^[A-Za-z][A-Za-z0-9]{0,127}$/

export const emptyManualResource: ManualResourceInput = { group: '', version: '', resource: '', kind: '', scope: 'namespaced' }

export function validateManualResource(input: ManualResourceInput): { resource: DynamicResource | null; errors: ManualResourceErrors } {
  const errors: ManualResourceErrors = {}
  const groupValue = input.group.trim().toLowerCase()
  const version = input.version.trim().toLowerCase()
  const resource = input.resource.trim().toLowerCase()
  const kindValue = input.kind.trim()
  if (groupValue && (!group.test(groupValue) || groupValue.includes('..'))) errors.group = 'Use a DNS name such as example.com, or leave it empty for the core group.'
  if (!segment.test(version)) errors.version = 'Use lowercase letters, digits and dashes, starting with a letter (for example v1 or v1beta1).'
  if (!segment.test(resource)) errors.resource = 'Use the plural resource name in lowercase (for example widgets).'
  if (kindValue && !kind.test(kindValue)) errors.kind = 'Use letters and digits only, starting with a letter.'
  if (Object.keys(errors).length > 0) return { resource: null, errors }
  return {
    resource: { group: groupValue, version, resource, kind: kindValue || resource, namespaced: input.scope === 'namespaced' },
    errors,
  }
}

/**
 * Reads the identity shortcuts people copy from kubectl and documentation:
 * `group/version/resource`, `version/resource` (core) and the kubectl
 * `resource.version.group` form. Returns null for anything else.
 */
export function parseResourceShorthand(text: string): Pick<ManualResourceInput, 'group' | 'version' | 'resource'> | null {
  const value = text.trim().toLowerCase()
  if (!value || /\s/.test(value)) return null
  const slashes = value.split('/')
  if (slashes.length === 3) return { group: slashes[0], version: slashes[1], resource: slashes[2] }
  if (slashes.length === 2) return segment.test(slashes[0]) ? { group: '', version: slashes[0], resource: slashes[1] } : null
  const dots = value.split('.')
  if (dots.length >= 3 && segment.test(dots[0]) && segment.test(dots[1])) return { resource: dots[0], version: dots[1], group: dots.slice(2).join('.') }
  return null
}
