import { useQuery } from '@tanstack/react-query'

import { getStatus } from '../../../api/client'

/** The active cluster selection, from the same cached status the pages already use. */
export function useDeleteSelection() {
  const status = useQuery({ queryKey: ['local-status'], queryFn: ({ signal }) => getStatus(signal), staleTime: 15_000 })
  const selection = status.data?.selection
  return selection ? { clusterProfileId: selection.clusterProfileId, context: selection.context, cluster: selection.cluster, generation: selection.generation } : null
}
