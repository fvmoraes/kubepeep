import type { Investigation } from '../../api/types'

export interface NextCheck {
  id: string
  text: string
  /** Deterministic origin: the observation the check is based on. */
  basis: string
  /** Related resource the user may open, resolved locally. */
  related?: { kind: string; namespace?: string | null; name: string }
}

const crashLoopCheck = (pod: { namespace?: string | null; name: string; reason?: string }): NextCheck | null =>
  pod.reason === 'CrashLoopBackOff'
    ? {
        id: `crashloop:${pod.namespace}/${pod.name}`,
        text: `Container in ${pod.name} is crash-looping. Open the Logs tab and enable “Previous container” to read the logs from before the last restart.`,
        basis: `Observed locally: waiting reason CrashLoopBackOff for ${pod.namespace}/${pod.name}.`,
      }
    : null

const pendingCheck = (pod: { namespace?: string | null; name: string; status?: string }): NextCheck | null =>
  pod.status === 'Pending'
    ? {
        id: `pending:${pod.namespace}/${pod.name}`,
        text: `${pod.name} is Pending. Check the Events page for scheduling messages (FailedScheduling, unschedulable) and any volume it waits for.`,
        basis: `Observed locally: status Pending for ${pod.namespace}/${pod.name}.`,
      }
    : null

// Deterministic next checks for the Investigation tab, restricted to the two
// initial cases from the evolution plan: CrashLoopBackOff and Pod Pending.
// Correlation is never causal — every check names its local basis and the
// suggested action is a permitted read, never a mutation.
export function nextChecks(value: Investigation): NextCheck[] {
  const checks: NextCheck[] = []
  // The local index always publishes a target; stay defensive against partial
  // payloads so a rendering fault can never blank the Investigation tab.
  const target = value.target
  const candidates = target && target.kind === 'Pod'
    ? [{ namespace: target.namespace, name: target.name, status: target.status, reason: (target as { reason?: string }).reason }]
    : value.pods
  for (const pod of candidates) {
    const crashLoop = crashLoopCheck(pod)
    if (crashLoop) checks.push(crashLoop)
    const pending = pendingCheck(pod)
    if (pending) checks.push(pending)
  }
  return checks
}
