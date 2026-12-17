// Display calculations only: never schedule or trigger an APT operation.

function validTimestamp(value) {
  return Number.isSafeInteger(value) && value > 0
}

export function aptRefreshSchedule(settings, refresh, now) {
  if (!settings || typeof settings.refresh_enabled !== 'boolean') {
    return { status: 'unavailable', at: null }
  }

  if (!settings.refresh_enabled) {
    return { status: 'disabled', at: null }
  }

  if (!refresh || !Number.isFinite(now) ||
      ![6, 12, 24, 48].includes(settings.refresh_every_hours)) {
    return { status: 'unavailable', at: null }
  }

  if (refresh.status === 'pending') {
    return { status: 'pending', at: null }
  }

  if (refresh.status === 'not_requested') {
    return { status: 'due', at: null }
  }

  if (!['success', 'failed', 'unknown'].includes(refresh.status) ||
      !validTimestamp(refresh.requestedAt) ||
      !validTimestamp(refresh.finishedAt) ||
      refresh.finishedAt < refresh.requestedAt) {
    return { status: 'unavailable', at: null }
  }

  const at = refresh.finishedAt + settings.refresh_every_hours * 3600

  return {
    status: at <= now ? 'due' : 'scheduled',
    at,
  }
}

export function aptReadSchedule(settings, inventory, now) {
  if (!settings ||
      ![1, 3, 6].includes(settings.read_every_hours) ||
      !Number.isFinite(now) ||
      !['ok', 'error'].includes(inventory?.status) ||
      !validTimestamp(inventory?.lastAttemptAt)) {
    return { status: 'unavailable', at: null }
  }

  const at = inventory.lastAttemptAt + settings.read_every_hours * 3600

  return {
    status: at <= now ? 'due' : 'estimated',
    at,
  }
}
