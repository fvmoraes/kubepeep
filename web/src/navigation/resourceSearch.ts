import type { DynamicResource } from '../api/types'

/**
 * Local, ranked search over the cached API resource catalog. It never touches
 * the network, so results appear on every keystroke even while discovery is
 * still running or the API server is slow. Every whitespace separated token
 * has to match; a token matches the resource name, Kind, short names (aliases),
 * API group or version. Composite forms people type or paste also work:
 * `widgets.example.test`, `example.test/v1`, `Widget.example.test`.
 */
export interface CatalogSearchIndex {
  readonly size: number
  search(query: string, limit?: number): DynamicResource[]
}

interface Entry {
  resource: DynamicResource
  /** Primary names first: resource, Kind and aliases rank above group and version. */
  names: string[]
  group: string
  version: string
  composites: string[]
}

const NAME_WEIGHT = 1
const GROUP_WEIGHT = 0.6
const VERSION_WEIGHT = 0.5
const COMPOSITE_WEIGHT = 0.9

function matchScore(field: string, token: string): number {
  if (!field) return 0
  if (field === token) return 100
  if (field.startsWith(token)) return 60
  const index = field.indexOf(token)
  if (index < 0) return 0
  const before = field[index - 1]
  return before === '.' || before === '-' || before === '/' ? 40 : 20
}

function buildEntry(resource: DynamicResource): Entry {
  const resourceName = resource.resource.toLowerCase()
  const kind = resource.kind.toLowerCase()
  const group = (resource.group || '').toLowerCase()
  const version = resource.version.toLowerCase()
  const groupPart = group || 'core'
  return {
    resource,
    names: [resourceName, kind, ...(resource.shortNames ?? []).map(name => name.toLowerCase())],
    group: groupPart,
    version,
    composites: [
      `${resourceName}.${group}`,
      `${kind}.${group}`,
      `${groupPart}/${version}`,
      `${resourceName}.${version}.${group}`,
      `${groupPart}/${version}/${resourceName}`,
    ],
  }
}

function scoreToken(entry: Entry, token: string): number {
  let best = 0
  for (const name of entry.names) best = Math.max(best, matchScore(name, token) * NAME_WEIGHT)
  best = Math.max(best, matchScore(entry.group, token) * GROUP_WEIGHT, matchScore(entry.version, token) * VERSION_WEIGHT)
  for (const composite of entry.composites) best = Math.max(best, matchScore(composite, token) * COMPOSITE_WEIGHT)
  return best
}

export function buildCatalogSearchIndex(resources: readonly DynamicResource[]): CatalogSearchIndex {
  const entries = resources.map(buildEntry)
  return {
    size: entries.length,
    search(query, limit = Number.POSITIVE_INFINITY) {
      const tokens = query.toLowerCase().split(/\s+/).filter(Boolean)
      if (tokens.length === 0) return entries.slice(0, limit).map(entry => entry.resource)
      const scored: Array<{ entry: Entry; score: number }> = []
      for (const entry of entries) {
        let total = 0
        for (const token of tokens) {
          const score = scoreToken(entry, token)
          if (score === 0) { total = 0; break }
          total += score
        }
        if (total > 0) scored.push({ entry, score: total + (entry.resource.preferred ? 5 : 0) })
      }
      // Equal scores keep the catalog order (the server sorts it), so the list is stable.
      scored.sort((left, right) => right.score - left.score)
      return scored.slice(0, limit).map(item => item.entry.resource)
    },
  }
}

/** One-shot convenience for callers that search once. Prefer the index for typing. */
export function searchCatalog(resources: readonly DynamicResource[], query: string, limit?: number): DynamicResource[] {
  return buildCatalogSearchIndex(resources).search(query, limit)
}
