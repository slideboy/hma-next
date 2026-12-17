import { ApiError } from './adminAuth.js'

// Duration since the Manager accepted the request.
// This is not the actual execution time of the privileged helper.
export function formatOperationElapsed(requestedAt, nowSeconds) {
  if (!Number.isSafeInteger(requestedAt) || requestedAt <= 0 ||
      !Number.isFinite(nowSeconds) || nowSeconds < requestedAt) {
    return '—'
  }

  const elapsed = Math.floor(nowSeconds - requestedAt)
  const hours = Math.floor(elapsed / 3600)
  const minutes = Math.floor((elapsed % 3600) / 60)
  const seconds = elapsed % 60

  return [hours, minutes, seconds]
    .map(value => String(value).padStart(2, '0'))
    .join(':')
}


// Only operations still awaiting a confirmed outcome need fast polling.
export function activeMaintenanceOperations(refresh, install, reboot, attempt = null) {
  const active = []

  if (refresh?.status === 'pending') active.push('refresh')
  if (install?.status === 'pending') active.push('install')
  if (attempt || ['pending', 'accepted'].includes(reboot?.status)) active.push('reboot')

  return active
}


// A newly observed successful refresh requires a new inventory read.
export function refreshSuccessNeedsInventory(previous, next) {
  return next?.status === 'success' &&
    (previous?.status !== 'success' ||
      previous.operationId !== next.operationId ||
      previous.finishedAt !== next.finishedAt)
}

export function postInstallReportsPending(install, systemAt, inventoryAt) {
  const finishedAt = install?.finishedAt

  if (install?.status !== 'success' ||
      !Number.isSafeInteger(finishedAt) || finishedAt <= 0) {
    return { system: false, inventory: false }
  }

  return {
    system: !Number.isSafeInteger(systemAt) || systemAt <= finishedAt,
    inventory: !Number.isSafeInteger(inventoryAt) || inventoryAt < finishedAt,
  }
}


// A communication failure does not establish a reboot outcome.
export function isTemporaryManagerError(error) {
  return error instanceof TypeError ||
    ['TimeoutError', 'AbortError'].includes(error?.name) ||
    (error instanceof ApiError && [502, 503, 504].includes(error.status))
}

export function isExplicitRebootRefusal(error) {
  return error instanceof ApiError &&
    [400, 403, 404, 405, 409, 413, 415, 422].includes(error.status)
}

export function rebootFollowup(reboot, attempt, nowSeconds) {
  const active = Boolean(attempt ||
    ['pending', 'accepted'].includes(reboot?.status))
  const since = attempt?.startedAt ?? reboot?.requestedAt

  return {
    active,
    overdue: active &&
      Number.isFinite(since) && since > 0 &&
      Number.isFinite(nowSeconds) && nowSeconds - since >= 180,
  }
}

// Only a new Manager-recorded request resolves an uncertain submission.
export function rebootAttemptResult(attempt, reboot, nowSeconds) {
  if (!attempt) return null

  if (['pending', 'accepted', 'completed', 'expired', 'busy', 'failed'].includes(reboot?.status) &&
      Number.isSafeInteger(reboot.requestedAt) &&
      reboot.requestedAt > attempt.previousRequestedAt) {
    return 'observed'
  }

  return rebootFollowup(reboot, attempt, nowSeconds).overdue
    ? 'unconfirmed' : 'waiting'
}
