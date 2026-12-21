// L'identifiant interne reste stable ; seul le nom visible est personnalisable.
export function machineLabel(item) {
  if (!item) return '—'
  return (typeof item.displayName === 'string' && item.displayName.trim()) || item.id || '—'
}

// Preserve the existing order of all other machines.
export function managerHostFirst(machines) {
  return [
    ...machines.filter(item => item.managerHost === true),
    ...machines.filter(item => item.managerHost !== true),
  ]
}

// Reports are optional. Old or disconnected Agents must never show stale
// resource measurements as current; maintenance remains unavailable.
export function agentUpgradeTarget(installed, available) {
  return installed && available && installed !== available
    ? available
    : null
}

// Display eligibility only. Privileged actions keep their independent guards.
export function supportsDebianAPT(item) {
  return typeof item?.os === 'string' && /^Debian GNU\/Linux(?:\s|$)/.test(item.os)
}

export function presentAgentMachine(record, nowSeconds) {
  const system = record.system
  const connected = record.seenAt > 0 &&
    Math.abs(nowSeconds - record.seenAt) < record.offlineAfterSeconds
  const systemFresh = connected && !record.stopAcknowledgedAt &&
    system?.reportedAt > 0 &&
    Math.abs(nowSeconds - system.reportedAt) <= 90
  const metrics = record.metrics
  const fresh = connected && !record.stopAcknowledgedAt && metrics &&
    Math.abs(nowSeconds - metrics.reportedAt) <= 90
  const currentMetrics = fresh ? metrics : null
  const hasMeasurement = currentMetrics && (currentMetrics.cpuPercent != null ||
    currentMetrics.memoryPercent != null || currentMetrics.diskPercent != null || currentMetrics.network != null)
  const apt = record.aptMaintenance
  const debian = supportsDebianAPT(system)
  // A regular scan runs every 6 hours. An old successful scan is not current.
  const aptFresh = apt?.lastAttemptAt > 0 && apt.lastAttemptAt <= nowSeconds + 300 &&
    nowSeconds - apt.lastAttemptAt <= 12 * 3600
  const currentAPT = debian && connected && !record.stopAcknowledgedAt && aptFresh && apt?.status === 'ok' ? apt : null
  return {
    id: record.id,
    displayName: record.name,
    managerHost: record.managerHost === true,
    ...(record.maintenanceGuard !== undefined ? { maintenanceGuard: record.maintenanceGuard } : {}),
    maintenanceActivity: record.maintenanceActivity ?? null,
    ip: record.ip,
    connected,
    removalAllowed: !connected || (record.stopAcknowledgedAt > 0 &&
      record.stopAcknowledgedAt >= record.seenAt),
    pendingAgent: record.seenAt === 0,
    stopRequestedAt: record.stopRequestedAt ?? 0,
    stopAcknowledgedAt: record.stopAcknowledgedAt ?? 0,
    os: system?.os ?? null,
    kernel: system?.kernel ?? '—',
    installedKernel: systemFresh ? (system.installedKernel ?? null) : null,
    arch: system?.arch ?? '—',
    cpuModel: system?.cpuModel ?? null,
    uptimeSeconds: system?.uptimeSeconds ?? null,
    systemReportedAt: system?.reportedAt ?? null,
    cpu: currentMetrics?.cpuPercent ?? null,
    memory: currentMetrics?.memoryPercent ?? null,
    disk: currentMetrics?.diskPercent ?? null,
    networkRxBps: currentMetrics?.network?.receiveBps ?? null,
    networkTxBps: currentMetrics?.network?.transmitBps ?? null,
    metricsReportedAt: hasMeasurement ? currentMetrics.reportedAt : null,
    updates: currentAPT?.updates ?? null,
    security: currentAPT?.securityUpdates ?? null,
    maintenanceSupported: debian,
    maintenanceStatus: apt?.status ?? 'not_collected',
    maintenanceLastSuccessAt: apt?.lastSuccessAt ?? null,
    agentVersion: system?.agentVersion ?? null,
    agentUpgradeVersion: agentUpgradeTarget(
      system?.agentVersion, record.availableAgentVersion),
    rebootRequired: systemFresh ? (system.rebootRequired ?? null) : null,
  }
}

export function formatUptime(seconds, locale = 'fr') {
  if (!Number.isSafeInteger(seconds) || seconds < 0) return '—'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const parts = []
  if (days) parts.push(`${days} ${locale === 'fr' ? 'j' : 'd'}`)
  if (days || hours) parts.push(`${hours} h`)
  parts.push(`${minutes} min`)
  return parts.join(' ')
}

// A plan is only a prediction; the native runtime marker is the current state.
// A historical, failed or disconnected simulation must not predict a restart.
export function rebootCompletedForInstall(install, reboot) {
  return install?.status === 'success' &&
    reboot?.status === 'completed' &&
    Number.isSafeInteger(install.finishedAt) &&
    install.finishedAt > 0 &&
    Number.isSafeInteger(reboot.requestedAt) &&
    reboot.requestedAt >= install.finishedAt
}

// A newer installed kernel is reported independently of the native marker.
export function kernelRestartRecommended(machine) {
  return Boolean(machine?.connected && !machine.stopAcknowledgedAt &&
    machine.installedKernel && machine.kernel &&
    machine.kernel !== '—' &&
    machine.installedKernel !== '—' &&
    machine.installedKernel !== machine.kernel)
}

export function rebootNeeded(machine) {
  return Boolean(machine?.connected && !machine.stopAcknowledgedAt &&
    (machine.rebootRequired === true || kernelRestartRecommended(machine)))
}

// Keep the same post-install safety conditions as the Manager.
export function rebootJustifiedAfterInstall(machine, install, nowSeconds) {
  const reported = machine?.systemReportedAt
  const finished = install?.finishedAt

  return Boolean(
    rebootNeeded(machine) &&
    !machine.stopRequestedAt &&
    supportsDebianAPT(machine) &&
    install?.status === 'success' &&
    Number.isSafeInteger(finished) && finished > 0 &&
    Number.isSafeInteger(reported) && reported > finished &&
    Number.isFinite(nowSeconds) &&
    reported <= nowSeconds && nowSeconds - reported <= 90
  )
}

export function maintenanceOverview(machines) {
  const pending = []
  const current = []
  const unavailable = []

  for (const item of machines) {
    if (!item.connected || item.stopRequestedAt || item.stopAcknowledgedAt) {
      unavailable.push(item)
    } else if (item.updates > 0 || rebootNeeded(item)) {
      pending.push(item)
    } else if (item.updates === 0 &&
        item.kernel !== '—' &&
        systemRebootKey(item) === 'detail.latestKernelRunning') {
      current.push(item)
    } else {
      unavailable.push(item)
    }
  }

  const measured = machines.filter(item =>
    item.connected && Number.isSafeInteger(item.updates) && item.updates >= 0)

  return {
    pending: managerHostFirst(pending.sort(
      (a, b) => (b.updates ?? 0) - (a.updates ?? 0))),
    current: managerHostFirst(current),
    unavailable: managerHostFirst(unavailable),
    updateTotal: measured.length
      ? measured.reduce((total, item) => total + item.updates, 0) : '—',
    securityTotal: measured.length &&
      measured.every(item => Number.isFinite(item.security))
      ? measured.reduce((total, item) => total + item.security, 0) : '—',
  }
}

export function systemRebootKey(machine) {
  if (machine?.rebootRequired === true) return 'detail.rebootRequired'
  if (kernelRestartRecommended(machine)) return 'detail.rebootRecommendedKernel'
  if (machine?.connected && !machine.stopAcknowledgedAt &&
      machine.installedKernel &&
      machine.installedKernel === machine.kernel &&
      machine.rebootRequired === false) {
    return 'detail.latestKernelRunning'
  }
  return machine?.rebootRequired === false ? 'detail.rebootNotSignaled' : 'detail.rebootUnknown'
}

export function maintenanceRebootKey(machine, maintenanceState, readError = false) {
  if (machine?.rebootRequired === true) return 'detail.rebootRequired'
  if (kernelRestartRecommended(machine)) return 'detail.rebootRecommendedKernel'
  const sim = maintenanceState?.simulation
  if (machine?.connected && !machine.stopAcknowledgedAt && supportsDebianAPT(machine) &&
      !readError && maintenanceState?.status === 'ok' && sim?.status === 'ok' &&
      sim?.lastAttemptAt === maintenanceState?.lastAttemptAt &&
      Array.isArray(sim?.plan?.operations) &&
      sim.plan.operations.some(op => (op.action === 'install' || op.action === 'upgrade') &&
        /^linux-image-[0-9]/.test(op.name))) {
    return 'machineMaint.rebootPlannedKernel'
  }
  return systemRebootKey(machine)
}

// Refreshing repository indexes and reading the resulting cache are distinct.
export function aptCacheMessageKey(refreshState, maintenance) {
  if (refreshState?.status !== 'success' ||
      !Number.isSafeInteger(refreshState.requestedAt) ||
      refreshState.requestedAt <= 0 ||
      !Number.isSafeInteger(refreshState.finishedAt) ||
      refreshState.finishedAt <= 0) return 'machineMaint.cacheWarning'

  if (maintenance?.status !== 'ok' || !maintenance.inventory ||
      !Number.isSafeInteger(maintenance.lastSuccessAt) ||
      maintenance.lastSuccessAt <= refreshState.requestedAt) {
    return 'machineMaint.cacheAfterRefreshPendingRead'
  }

  return 'machineMaint.cacheAfterRefresh'
}

// Display only: unknown or in-progress results must never appear successful.
export function maintenanceStatusTone(status) {
  switch (status) {
    case 'success':
    case 'completed':
    case 'detail.latestKernelRunning':
      return 'success'
    case 'failed':
    case 'expired':
      return 'error'
    case 'busy':
    case 'unknown':
    case 'detail.rebootRequired':
    case 'detail.rebootRecommendedKernel':
    case 'machineMaint.rebootPlannedKernel':
      return 'warning'
    default:
      return 'neutral'
  }
}


// ERG-01: presentation of the current APT plan, independent of actions.
export function aptPlanDisplay({
  machine, maintenance, install, nowSeconds,
  readError = false, installReadError = false,
}) {
  const simulation = maintenance?.simulation
  const plan = simulation?.plan
  const attempt = maintenance?.lastAttemptAt

  const current = Boolean(
    machine?.connected && !machine.stopAcknowledgedAt &&
    !readError &&
    maintenance?.status === 'ok' &&
    simulation?.status === 'ok' &&
    Number.isSafeInteger(attempt) && attempt > 0 &&
    Number.isFinite(nowSeconds) &&
    attempt <= nowSeconds + 300 &&
    nowSeconds - attempt <= 12 * 3600 &&
    simulation.lastAttemptAt === attempt &&
    plan
  )

  const successful = !installReadError &&
    install?.status === 'success' &&
    Number.isSafeInteger(install.finishedAt) &&
    install.finishedAt > 0

  const pending = successful &&
    (!Number.isSafeInteger(attempt) ||
      attempt < install.finishedAt)

  const empty = current &&
    Array.isArray(plan.operations) &&
    plan.operations.length === 0 &&
    plan.notUpgraded === 0 &&
    maintenance.inventory?.updates === 0

  return {
    mode: pending
      ? 'pending'
      : successful && empty
        ? 'after'
        : 'plan',
    historical: Boolean(plan && (!current || pending)),
  }
}
