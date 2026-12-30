import { useQuery, type QueryClient } from '@tanstack/react-query'

import { getResourceDiscovery } from '../../api/client'
import type { ResourceDiscovery } from '../../api/types'

/** What identifies the environment a catalog belongs to. */
export interface CatalogSelection {
  clusterProfileId: number
  context: string
  cluster: string
  generation: string
}

/** How often the catalog is polled while the backend reports a running sync. */
export const catalogSyncPollMs = 1_500

/**
 * The key names the cluster and context, not the selection generation. The
 * backend keeps the catalog across generations of the same cluster, so the
 * client keeps it too: reopening a screen or changing namespace scope shows the
 * cached catalog at once. A different context is a different key and can never
 * show another environment's resources.
 */
export function catalogQueryKey(selection: Pick<CatalogSelection, 'clusterProfileId' | 'context' | 'cluster'>) {
  return ['resource-discovery', selection.clusterProfileId, selection.context, selection.cluster] as const
}

/**
 * Reads the cached catalog and, while the backend is syncing, polls until the
 * sync finishes. The request never waits for the cluster, so it is safe to use
 * from any screen.
 */
export function useResourceCatalog(selection: CatalogSelection | null | undefined, enabled = true) {
  return useQuery<ResourceDiscovery>({
    queryKey: selection ? catalogQueryKey(selection) : ['resource-discovery', 'none'],
    queryFn: ({ signal }) => getResourceDiscovery(false, signal, selection!.generation),
    enabled: Boolean(selection) && enabled,
    staleTime: 10_000,
    gcTime: 30 * 60_000,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: query => query.state.data?.syncing ? catalogSyncPollMs : false,
  })
}

/** Warms the catalog so a later dialog or link opens from memory. Cheap and idempotent. */
export function prefetchResourceCatalog(client: QueryClient, selection: CatalogSelection): Promise<void> {
  return client.prefetchQuery({
    queryKey: catalogQueryKey(selection),
    queryFn: ({ signal }) => getResourceDiscovery(false, signal, selection.generation),
    staleTime: 10_000,
  })
}

/** "3m ago" for a sync time, or null when there has been no sync. */
export function syncedAgo(syncedAt: string | null | undefined, now = Date.now()): string | null {
  if (!syncedAt) return null
  const seconds = Math.max(0, Math.round((now - new Date(syncedAt).getTime()) / 1000))
  if (!Number.isFinite(seconds)) return null
  if (seconds < 10) return 'just now'
  if (seconds < 60) return `${seconds}s ago`
  if (seconds < 3_600) return `${Math.floor(seconds / 60)}m ago`
  if (seconds < 86_400) return `${Math.floor(seconds / 3_600)}h ago`
  return `${Math.floor(seconds / 86_400)}d ago`
}
