import { readMaintenanceGuard } from './maintenanceGuard.js'

// The Manager serves the frontend and API on the same HTTPS origin.
// JavaScript never reads the HttpOnly session cookie.
export class ApiError extends Error {
  constructor(status, code = null) {
    super(`Administrator API returned HTTP ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

const csrfPattern = /^[A-Za-z0-9_-]{43}$/

function asRecord(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new Error('Invalid administrator API response')
  }
  return value
}

function readCSRF(value) {
  if (typeof value !== 'string' || !csrfPattern.test(value)) {
    throw new Error('Invalid administrator CSRF response')
  }
  return value
}

function readExpiration(value) {
  if (typeof value !== 'string' || !Number.isFinite(Date.parse(value))) {
    throw new Error('Invalid administrator session expiration')
  }
  return value
}

async function adminRequest(path, method, {
  body, csrfToken, signal,
  contentType = 'application/json',
  confirmRestore = false,
} = {}) {
  const headers = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = contentType
  if (confirmRestore) headers['X-HMA-Restore'] = 'confirm'
  if (csrfToken !== undefined) headers['X-CSRF-Token'] = csrfToken

  return fetch(path, {
    method,
    headers,
    body,
    credentials: 'same-origin',
    mode: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
    referrerPolicy: 'no-referrer',
    ...(signal ? { signal } : {}),
  })
}

async function maintenanceRequestError(response) {
  let code = null
  if (response.status === 409) {
    try {
      const result = await response.json()
      if (['manager_host_busy', 'remote_maintenance_busy'].includes(result?.error?.code)) {
        code = result.error.code
      }
    } catch { /* Preserve the original HTTP status for malformed error bodies. */ }
  }
  return new ApiError(response.status, code)
}

async function readAdminJSON(response) {
  if (!response.ok) throw new ApiError(response.status)
  return asRecord(await response.json())
}

export async function adminSetupRequired() {
  const response = await adminRequest('/api/v1/admin/setup-status', 'GET')
  const result = await readAdminJSON(response)
  if (typeof result.setup_required !== 'boolean') throw new Error('Invalid setup status')
  return result.setup_required
}

export async function adminSetup(username, password, confirmPassword) {
  const response = await adminRequest('/api/v1/admin/setup', 'POST', {
    body: JSON.stringify({ username, password, confirm_password: confirmPassword }),
  })
  if (response.status !== 201) throw new ApiError(response.status)
}

export async function adminLogin(username, password) {
  const response = await adminRequest('/api/v1/admin/login', 'POST', {
    body: JSON.stringify({ username, password }),
  })
  const result = await readAdminJSON(response)
  return {
    csrfToken: readCSRF(result.csrf_token),
    expiresAt: readExpiration(result.expires_at),
  }
}

// Read the actual running Manager build version; never infer it from the UI.
export async function adminManagerVersion() {
  const response = await adminRequest('/api/v1/version', 'GET')
  const result = await readAdminJSON(response)
  if (typeof result.version !== 'string' ||
      !/^[A-Za-z0-9][A-Za-z0-9.+_-]{0,80}$/.test(result.version)) {
    throw new Error('Invalid Manager version response')
  }
  return result.version
}

export async function adminSession() {
  const response = await adminRequest('/api/v1/admin/session', 'GET')
  const result = await readAdminJSON(response)
  if (result.authenticated !== true) throw new Error('Invalid administrator session response')
  return { expiresAt: readExpiration(result.expires_at) }
}

export async function adminRenewCSRF() {
  // No request body: the server checks Origin and the session cookie.
  const response = await adminRequest('/api/v1/admin/csrf', 'POST')
  const result = await readAdminJSON(response)
  return { csrfToken: readCSRF(result.csrf_token) }
}

export async function adminLogout(csrfToken) {
  const response = await adminRequest('/api/v1/admin/logout', 'POST', {
    csrfToken: readCSRF(csrfToken),
  })
  if (!response.ok) throw new ApiError(response.status)
  if (response.status !== 204) throw new Error('Unexpected administrator logout response')
}

function readMachineSystem(value) {
  if (value == null) return null
  if (typeof value !== 'object' || Array.isArray(value)) throw new Error('Invalid machine system report')
  for (const [field, maxBytes] of [
    ['os', 160], ['kernel', 120], ['installed_kernel', 120], ['arch', 32],
    ['cpu_model', 160], ['agent_version', 40],
  ]) {
    const label = value[field]
    if (label !== undefined && (typeof label !== 'string' || !label.trim() ||
        new TextEncoder().encode(label).length > maxBytes || /[\u0000-\u001f\u007f-\u009f]/u.test(label))) {
      throw new Error('Invalid machine system report')
    }
  }
  if (value.installed_kernel !== undefined && !value.kernel) {
    throw new Error('Invalid machine system report')
  }
  const rebootRequired = value.reboot_required ?? null
  if (rebootRequired !== null && typeof rebootRequired !== 'boolean') {
    throw new Error('Invalid machine reboot status')
  }
  const uptime = value.uptime_seconds ?? null
  if (!Number.isSafeInteger(value.reported_at) || value.reported_at <= 0 ||
      (uptime !== null && (!Number.isSafeInteger(uptime) || uptime < 0 || uptime > 3155760000))) {
    throw new Error('Invalid machine system report')
  }
  return {
    os: value.os ?? null,
    kernel: value.kernel ?? null,
    installedKernel: value.installed_kernel ?? null,
    arch: value.arch ?? null,
    cpuModel: value.cpu_model ?? null,
    uptimeSeconds: uptime,
    agentVersion: value.agent_version ?? null,
    rebootRequired,
    reportedAt: value.reported_at,
  }
}

function readMachineMetrics(value) {
  if (value == null) return null
  if (typeof value !== 'object' || Array.isArray(value) ||
      !Number.isSafeInteger(value.reported_at) || value.reported_at <= 0) {
    throw new Error('Invalid machine metrics report')
  }
  for (const field of ['cpu_percent', 'memory_percent', 'disk_percent']) {
    const percent = value[field]
    if (percent != null && (typeof percent !== 'number' || !Number.isFinite(percent) || percent < 0 || percent > 100)) {
      throw new Error('Invalid machine metrics report')
    }
  }
  let network = null
  if (value.network != null) {
    const n = value.network
    if (typeof n !== 'object' || Array.isArray(n) ||
        typeof n.interface !== 'string' || !/^[A-Za-z0-9][A-Za-z0-9_.:-]{0,31}$/.test(n.interface) ||
        !Number.isSafeInteger(n.receive_bps) || n.receive_bps < 0 || n.receive_bps > 1e12 ||
        !Number.isSafeInteger(n.transmit_bps) || n.transmit_bps < 0 || n.transmit_bps > 1e12) {
      throw new Error('Invalid machine metrics report')
    }
    network = { interface: n.interface, receiveBps: n.receive_bps, transmitBps: n.transmit_bps }
  }
  return {
    cpuPercent: value.cpu_percent ?? null,
    memoryPercent: value.memory_percent ?? null,
    diskPercent: value.disk_percent ?? null,
    network,
    reportedAt: value.reported_at,
  }
}

// Optional fleet summary only. Full packages are fetched on the machine page.
function readAPTFleetSummary(value) {
  if (value == null) return null
  const raw = asRecord(value)
  const status = raw.status
  const errorCode = raw.error_code ?? ''
  const lastAttemptAt = raw.last_attempt_at
  const lastSuccessAt = raw.last_success_at ?? 0
  const updates = raw.updates ?? null
  const securityUpdates = raw.security_updates ?? null
  if (!['ok', 'error'].includes(status) ||
      !Number.isSafeInteger(lastAttemptAt) || lastAttemptAt <= 0 ||
      !Number.isSafeInteger(lastSuccessAt) || lastSuccessAt < 0 ||
      (updates !== null && (!Number.isSafeInteger(updates) || updates < 0 || updates > 5000)) ||
      (securityUpdates !== null && (!Number.isSafeInteger(securityUpdates) || securityUpdates < 0 ||
        updates === null || securityUpdates > updates)) ||
      (status === 'ok' && (errorCode !== '' || lastSuccessAt === 0 || updates === null)) ||
      (status === 'error' && !['no_indexes', 'query_failed', 'invalid_result'].includes(errorCode)) ||
      ((lastSuccessAt === 0) !== (updates === null))) {
    throw new Error('Invalid APT fleet summary')
  }
  return { status, errorCode, lastAttemptAt, lastSuccessAt, updates, securityUpdates }
}

function readAgentOfflineSeconds(seconds) {
  if (![60, 75, 90].includes(seconds)) {
    throw new Error('Invalid Agent offline delay')
  }
  return seconds
}

export async function adminAgentAvailability() {
  const response = await adminRequest('/api/v1/admin/agent-availability', 'GET')
  const result = await readAdminJSON(response)
  return readAgentOfflineSeconds(result.offline_after_seconds)
}

export async function adminSaveAgentAvailability(seconds, csrfToken) {
  const response = await adminRequest('/api/v1/admin/agent-availability', 'PATCH', {
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify({
      offline_after_seconds: readAgentOfflineSeconds(seconds),
    }),
  })
  const result = await readAdminJSON(response)
  const saved = readAgentOfflineSeconds(result.offline_after_seconds)
  if (saved !== seconds) throw new Error('Agent offline delay not confirmed')
  return saved
}

const knownMaintenanceActivities = new Set([
  'apt_refresh', 'apt_install', 'apt_cleanup', 'reboot', 'agent_upgrade',
])
function readFleetMaintenanceActivity(value) {
  if (typeof value !== 'string' || !knownMaintenanceActivities.has(value)) {
    throw new Error('Invalid maintenance activity')
  }
  return value
}

// The inventory is sourced exclusively from the Manager, never from local state.
export async function adminMachines() {
  const response = await adminRequest('/api/v1/admin/machines', 'GET')
  const result = await readAdminJSON(response)
  if (!Array.isArray(result.machines)) throw new Error('Invalid machine inventory response')
  const offlineAfterSeconds = readAgentOfflineSeconds(result.offline_after_seconds)
  const availableAgentVersion = result.available_agent_version ?? ''
  if (availableAgentVersion !== '' && !validUpgradeVersion(availableAgentVersion)) {
    throw new Error('Invalid available Agent version')
  }
  let hostCount = 0
  return result.machines.map((value) => {
    const record = asRecord(value)
    if (typeof record.manager_host !== 'boolean') {
      throw new Error('Invalid Manager host status')
    }
    if (record.manager_host && ++hostCount > 1) {
      throw new Error('Multiple Manager hosts')
    }
    const stopRequestedAt = record.stop_requested_at ?? 0
    const stopAcknowledgedAt = record.stop_acknowledged_at ?? 0
    if (typeof record.id !== 'string' || !/^[A-Za-z0-9_-]{22}$/.test(record.id) ||
        typeof record.name !== 'string' || !record.name || record.name.length > 63 ||
        typeof record.ip !== 'string' || !record.ip ||
        !Number.isSafeInteger(record.seen_at) || record.seen_at < 0 ||
        !Number.isSafeInteger(stopRequestedAt) || stopRequestedAt < 0 ||
        !Number.isSafeInteger(stopAcknowledgedAt) || stopAcknowledgedAt < 0 ||
        (stopAcknowledgedAt > 0 && (stopRequestedAt === 0 || stopAcknowledgedAt < stopRequestedAt))) {
      throw new Error('Invalid machine inventory record')
    }
    return {
      id: record.id, name: record.name, ip: record.ip, seenAt: record.seen_at,
      managerHost: record.manager_host,
      ...(record.maintenance_guard !== undefined ? { maintenanceGuard: readMaintenanceGuard(record.maintenance_guard) } : {}),
      ...(record.maintenance_activity !== undefined ? { maintenanceActivity: readFleetMaintenanceActivity(record.maintenance_activity) } : {}),
      offlineAfterSeconds,
      availableAgentVersion,
      stopRequestedAt, stopAcknowledgedAt,
      system: readMachineSystem(record.system), metrics: readMachineMetrics(record.metrics),
      aptMaintenance: readAPTFleetSummary(record.apt_maintenance),
    }
  })
}


// A simulation is a read-only observation, never permission to install.
// Missing or partial plans must not be presented as an empty successful plan.
const aptSimulationNamePattern = /^[A-Za-z0-9][A-Za-z0-9+.-]*(:[A-Za-z0-9_-]+)?$/
const aptSimulationVersionPattern = /^[A-Za-z0-9][A-Za-z0-9.+:~_-]*$/

function readAPTSimulationPlan(value) {
  const raw = asRecord(value)
  const { upgrades, installs, removals, notUpgraded, operations } = raw
  if (!Array.isArray(upgrades) || !Array.isArray(installs) || !Array.isArray(removals) ||
      !Array.isArray(operations) || !Number.isSafeInteger(notUpgraded) ||
      notUpgraded < 0 || notUpgraded > 5000 || operations.length > 5000 ||
      upgrades.length + installs.length + removals.length !== operations.length) {
    throw new Error('Invalid APT simulation plan')
  }
  const expected = new Map()
  for (const [action, names] of [['upgrade', upgrades], ['install', installs], ['remove', removals]]) {
    let previous = ''
    for (const name of names) {
      if (typeof name !== 'string' || name.length > 128 ||
          !aptSimulationNamePattern.test(name) || name <= previous || expected.has(name)) {
        throw new Error('Invalid APT simulation package list')
      }
      previous = name
      expected.set(name, action)
    }
  }
  const parsed = []
  let previous = ''
  for (const entry of operations) {
    const op = asRecord(entry)
    const { name, action } = op
    const currentVersion = op.currentVersion ?? ''
    const targetVersion = op.targetVersion ?? ''
    if (typeof name !== 'string' || name <= previous || expected.get(name) !==
        (action === 'purge' ? 'remove' : action)) {
      throw new Error('Invalid APT simulation operation')
    }
    previous = name
    const validVersion = (version) => typeof version === 'string' && version.length <= 192 &&
      aptSimulationVersionPattern.test(version)
    if ((action === 'upgrade' && (!validVersion(currentVersion) || !validVersion(targetVersion) || currentVersion === targetVersion)) ||
        (action === 'install' && (currentVersion !== '' || !validVersion(targetVersion))) ||
        ((action === 'remove' || action === 'purge') && (!validVersion(currentVersion) || targetVersion !== '')) ||
        !['upgrade', 'install', 'remove', 'purge'].includes(action)) {
      throw new Error('Invalid APT simulation version or action')
    }
    expected.delete(name)
    parsed.push({ name, action, currentVersion: currentVersion || null, targetVersion: targetVersion || null })
  }
  if (expected.size !== 0) throw new Error('Incomplete APT simulation operations')
  return { upgrades, installs, removals, notUpgraded, operations: parsed }
}

function readAPTSimulation(value) {
  if (value == null) return null // Old Agents/Managers did not send a simulation.
  const raw = asRecord(value)
  const status = raw.status
  const errorCode = raw.error_code ?? ''
  const lastAttemptAt = raw.last_attempt_at
  const lastSuccessAt = raw.last_success_at ?? 0
  if (!['ok', 'error'].includes(status) ||
      !Number.isSafeInteger(lastAttemptAt) || lastAttemptAt <= 0 ||
      !Number.isSafeInteger(lastSuccessAt) || lastSuccessAt < 0 || lastSuccessAt > lastAttemptAt ||
      (status === 'ok' && (errorCode !== '' || lastSuccessAt === 0)) ||
      (status === 'error' && !['simulation_failed', 'invalid_result'].includes(errorCode))) {
    throw new Error('Invalid APT simulation status')
  }
  let plan = null
  let checkedAt = null
  if (lastSuccessAt > 0) {
    checkedAt = raw.checkedAt
    if (typeof checkedAt !== 'string' || !Number.isFinite(Date.parse(checkedAt))) {
      throw new Error('Invalid APT simulation date')
    }
    plan = readAPTSimulationPlan(raw.plan)
  } else if (raw.checkedAt != null || raw.plan != null) {
    throw new Error('Unexpected APT simulation plan')
  }
  return { status, errorCode, lastAttemptAt, lastSuccessAt, checkedAt, plan }
}

// The maintenance list is separate from the 20-second machine inventory.
// A failed collection may include the last successful, explicitly dated snapshot.
export async function adminMachineMaintenance(id) {
  if (typeof id !== 'string' || !/^[A-Za-z0-9_-]{22}$/.test(id)) {
    throw new Error('Invalid maintenance machine identity')
  }
  const response = await adminRequest(`/api/v1/admin/machines/${id}/maintenance`, 'GET')
  const value = await readAdminJSON(response)
  if (value.status === 'not_collected') {
    if (Object.keys(value).length !== 1) throw new Error('Invalid maintenance state')
    return { status: 'not_collected', inventory: null, simulation: null, errorCode: null, lastAttemptAt: null, lastSuccessAt: null }
  }
  const status = value.status
  const errorCode = value.error_code ?? ''
  const lastAttemptAt = value.last_attempt_at
  const lastSuccessAt = value.last_success_at ?? 0
  if (!['ok', 'error'].includes(status) ||
      !Number.isSafeInteger(lastAttemptAt) || lastAttemptAt <= 0 ||
      !Number.isSafeInteger(lastSuccessAt) || lastSuccessAt < 0 ||
      (status === 'ok' && (errorCode !== '' || lastSuccessAt === 0)) ||
      (status === 'error' && !['no_indexes', 'query_failed', 'invalid_result'].includes(errorCode))) {
    throw new Error('Invalid maintenance state')
  }
  let inventory = null
  if (lastSuccessAt > 0) {
    const raw = asRecord(value.inventory)
    if (raw.source !== 'apt-local-cache' ||
        typeof raw.checkedAt !== 'string' || !Number.isFinite(Date.parse(raw.checkedAt)) ||
        !Number.isSafeInteger(raw.updates) || raw.updates < 0 || raw.updates > 5000 ||
        !Array.isArray(raw.packages) || raw.packages.length !== raw.updates) {
      throw new Error('Invalid APT inventory')
    }
    const securityUpdates = raw.securityUpdates ?? null
    if (securityUpdates !== null && (!Number.isSafeInteger(securityUpdates) ||
        securityUpdates < 0 || securityUpdates > raw.updates)) {
      throw new Error('Invalid APT security count')
    }
    const seen = new Set()
    const packages = raw.packages.map((entry) => {
      const pkg = asRecord(entry)
      if (typeof pkg.name !== 'string' || pkg.name.length > 128 ||
          !/^[A-Za-z0-9][A-Za-z0-9+.-]*(:[A-Za-z0-9_-]+)?$/.test(pkg.name) ||
          seen.has(pkg.name) ||
          typeof pkg.installedVersion !== 'string' ||
          typeof pkg.availableVersion !== 'string' ||
          !/^[A-Za-z0-9.+:~-]{1,192}$/.test(pkg.installedVersion) ||
          !/^[A-Za-z0-9.+:~-]{1,192}$/.test(pkg.availableVersion) ||
          pkg.installedVersion === pkg.availableVersion) {
        throw new Error('Invalid APT package')
      }
      const security = pkg.security ?? null
      if (security !== null && typeof security !== 'boolean') throw new Error('Invalid APT package security')
      seen.add(pkg.name)
      return { name: pkg.name, installedVersion: pkg.installedVersion, availableVersion: pkg.availableVersion, security }
    })
    inventory = { updates: raw.updates, securityUpdates, packages, checkedAt: raw.checkedAt }
  } else if (value.inventory != null) {
    throw new Error('Unexpected APT inventory')
  }
  const result = { status, errorCode, lastAttemptAt, lastSuccessAt, inventory, simulation: readAPTSimulation(value.simulation) }
  if (value.install_digest != null) {
    if (typeof value.install_digest !== 'string' || !/^[0-9a-f]{64}$/.test(value.install_digest) || status !== 'ok' || result.simulation?.status !== 'ok') throw new Error('Invalid installation digest')
    result.installDigest = value.install_digest
  }
  if (value.autoremove != null || value.autoremove_digest != null) {
    if (status !== 'ok') throw new Error('Unexpected cleanup observation')
    result.autoremove = readAPTAutoremove(value.autoremove, value.autoremove_digest)
  }
  return result
}

export function readAPTAutoremove(value, digest) {
  const raw = asRecord(value)
  if (raw.status === 'error') {
    if (!['simulation_failed', 'invalid_result'].includes(raw.error_code) ||
        raw.plan != null || raw.checkedAt != null || digest != null) {
      throw new Error('Invalid cleanup error')
    }
    return { status: 'error', plan: null, checkedAt: null, digest: null }
  }
  if (raw.status !== 'ok' || (raw.error_code ?? '') !== '' ||
      typeof raw.checkedAt !== 'string' || !Number.isFinite(Date.parse(raw.checkedAt))) {
    throw new Error('Invalid cleanup observation')
  }
  const plan = readAPTSimulationPlan(raw.plan)
  if (plan.upgrades.length || plan.installs.length || plan.operations.some(op => op.action !== 'remove') ||
      (plan.operations.length === 0 && digest != null) ||
      (digest != null && (typeof digest !== 'string' || !/^[0-9a-f]{64}$/.test(digest)))) {
    throw new Error('Invalid cleanup plan')
  }
  return { status: 'ok', plan, checkedAt: raw.checkedAt, digest: digest ?? null }
}

// The refresh operation is separate from the cached APT package inventory.
const aptRefreshIDPattern = /^[A-Za-z0-9_-]{22}$/

function readAPTRefreshState(value) {
  const state = asRecord(value)
  if (typeof state.capable !== 'boolean') throw new Error('Invalid APT refresh capability')
  if (state.status === 'not_requested') {
    if (Object.keys(state).sort().join(',') !== 'capable,status') throw new Error('Invalid APT refresh state')
    return { status: 'not_requested', capable: state.capable, operationId: null, requestedAt: 0, finishedAt: 0 }
  }
  const status = state.status
  const operationId = state.operation_id
  const requestedAt = state.requested_at
  const finishedAt = state.finished_at ?? 0
  if (!['pending', 'success', 'failed', 'unknown'].includes(status) ||
      typeof operationId !== 'string' || !aptRefreshIDPattern.test(operationId) ||
      !Number.isSafeInteger(requestedAt) || requestedAt <= 0 ||
      !Number.isSafeInteger(finishedAt) || finishedAt < 0 ||
      (status === 'pending' && finishedAt !== 0) ||
      (status !== 'pending' && finishedAt < requestedAt)) {
    throw new Error('Invalid APT refresh state')
  }
  return { status, capable: state.capable, operationId, requestedAt, finishedAt }
}

export async function adminMachineAPTRefresh(id) {
  if (!aptRefreshIDPattern.test(id)) throw new Error('Invalid APT machine identity')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/apt-refresh`, 'GET')
  return readAPTRefreshState(await readAdminJSON(response))
}

export async function adminRequestAPTRefresh(id, csrfToken) {
  if (!aptRefreshIDPattern.test(id)) throw new Error('Invalid APT machine identity')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/apt-refresh`, 'POST', {
    csrfToken: readCSRF(csrfToken),
  })
  if (response.status !== 202) {
    if (!response.ok) throw await maintenanceRequestError(response)
    throw new Error('Unexpected APT refresh request response')
  }
  const value = await readAdminJSON(response)
  if (value.status !== 'pending' || !aptRefreshIDPattern.test(value.operation_id)) {
    throw new Error('Invalid APT refresh request response')
  }
  return value.operation_id
}

// APT full-upgrade uses a separate command and status. The Manager never
// accepts arbitrary command-line options from the browser.
export function readAPTInstallState(value) {
  const state = asRecord(value)
  if (typeof state.capable !== 'boolean') throw new Error('Invalid APT install capability')
  if (state.status === 'not_requested') {
    if (Object.keys(state).sort().join(',') !== 'capable,status') throw new Error('Invalid APT install state')
    return { status: 'not_requested', capable: state.capable, operationId: null, requestedAt: 0, finishedAt: 0 }
  }
  const finishedAt = state.finished_at ?? 0
  if (!['pending', 'success', 'failed', 'unknown'].includes(state.status) ||
      typeof state.operation_id !== 'string' || !aptRefreshIDPattern.test(state.operation_id) ||
      !Number.isSafeInteger(state.requested_at) || state.requested_at <= 0 ||
      !Number.isSafeInteger(finishedAt) || finishedAt < 0 ||
      (state.status === 'pending' && finishedAt !== 0) ||
      (state.status !== 'pending' && finishedAt < state.requested_at)) {
    throw new Error('Invalid APT install state')
  }
  return { status: state.status, capable: state.capable, operationId: state.operation_id,
    requestedAt: state.requested_at, finishedAt }
}

export async function adminMachineAPTInstall(id) {
  if (!aptRefreshIDPattern.test(id)) throw new Error('Invalid APT machine identity')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/apt-install`, 'GET')
  return readAPTInstallState(await readAdminJSON(response))
}

export async function adminMachineAPTAutoremove(id) {
  if (!aptRefreshIDPattern.test(id)) throw new Error('Invalid APT machine identity')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/apt-autoremove`, 'GET')
  // Older Managers have no cleanup route.
  if (response.status === 404) return null
  const raw = await readAdminJSON(response)
  // A restored operation can remain active without a matching database row.
  if (raw.status === 'unknown' && raw.capable === false && raw.operation_id == null &&
      raw.requested_at == null && raw.finished_at == null) {
    return { status: 'unknown', capable: false, operationId: null, requestedAt: 0, finishedAt: 0 }
  }
  // The one-shot delivery is distinct from an acknowledged result.
  if (raw.status === 'sent') return { ...readAPTInstallState({ ...raw, status: 'pending' }), status: 'sent' }
  // An expired request may be displayed before the next heartbeat records it.
  if (raw.status === 'unknown' && (raw.finished_at ?? 0) === 0) {
    return { ...readAPTInstallState({ ...raw, status: 'pending' }), status: 'unknown' }
  }
  return readAPTInstallState(raw)
}

export async function adminRequestAPTAutoremove(id, confirmedName, csrfToken, confirmManagerHost, digest) {
  if (typeof digest !== 'string' || !/^[0-9a-f]{64}$/.test(digest)) throw new Error('Invalid cleanup digest')
  return requestAPTWrite(id, confirmedName, csrfToken, confirmManagerHost, digest)
}

export async function adminRequestAPTInstall(id, confirmedName, csrfToken, confirmManagerHost = false, digest) {
  if (typeof confirmManagerHost !== 'boolean') throw new Error('Invalid Manager host confirmation')
  if (typeof digest !== 'string' || !/^[0-9a-f]{64}$/.test(digest)) throw new Error('Invalid installation digest')
  return requestAPTWrite(id, confirmedName, csrfToken, confirmManagerHost, digest, false)
}

async function requestAPTWrite(id, confirmedName, csrfToken, confirmManagerHost, digest, cleanup = true) {
  if (typeof confirmManagerHost !== 'boolean') {
    throw new Error('Invalid Manager host confirmation')
  }
  if (!aptRefreshIDPattern.test(id) || typeof confirmedName !== 'string' ||
      !/^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$/.test(confirmedName)) {
    throw new Error('Invalid APT installation request')
  }
  const response = await adminRequest(`/api/v1/admin/machines/${id}/${cleanup ? 'apt-autoremove' : 'apt-install'}`, 'POST', {
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify({
      confirmName: confirmedName,
      ...(confirmManagerHost ? { confirmManagerHost: true } : {}),
      planDigest: digest,
    }),
  })
  if (response.status !== 202) {
    if (!response.ok) throw await maintenanceRequestError(response)
    throw new Error('Unexpected installation response')
  }
  const value = await readAdminJSON(response)
  if (value.status !== 'pending' || !aptRefreshIDPattern.test(value.operation_id)) {
    throw new Error('Invalid APT installation response')
  }
  return value.operation_id
}

// Host reboot is separate from APT and requires explicit administrator approval.
export function readRebootState(value) {
  const state = asRecord(value)
  if (typeof state.capable !== 'boolean') throw new Error('Invalid reboot capability')
  if (state.status === 'not_requested') {
    if (Object.keys(state).sort().join(',') !== 'capable,status') throw new Error('Invalid reboot state')
    return { status: 'not_requested', capable: state.capable, requestedAt: 0, acknowledgedAt: 0, finishedAt: 0 }
  }
  if (!['pending', 'accepted', 'completed', 'expired', 'busy', 'failed'].includes(state.status) ||
      !Number.isSafeInteger(state.requested_at) || state.requested_at <= 0 ||
      !Number.isSafeInteger(state.acknowledged_at ?? 0) || (state.acknowledged_at ?? 0) < 0 ||
      !Number.isSafeInteger(state.finished_at ?? 0) || (state.finished_at ?? 0) < 0) {
    throw new Error('Invalid reboot state')
  }
  return { status: state.status, capable: state.capable, requestedAt: state.requested_at,
    acknowledgedAt: state.acknowledged_at ?? 0, finishedAt: state.finished_at ?? 0 }
}

export async function adminMachineReboot(id) {
  if (!aptRefreshIDPattern.test(id)) throw new Error('Invalid reboot machine')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/reboot`, 'GET', {
    signal: AbortSignal.timeout(15000),
  })
  return readRebootState(await readAdminJSON(response))
}

export async function adminRequestMachineReboot(id, confirmedName, csrfToken, confirmManagerHost = false) {
  if (typeof confirmManagerHost !== 'boolean') {
    throw new Error('Invalid Manager host confirmation')
  }
  if (!aptRefreshIDPattern.test(id) || typeof confirmedName !== 'string' ||
      !/^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$/.test(confirmedName)) throw new Error('Invalid reboot request')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/reboot`, 'POST', {
    signal: AbortSignal.timeout(15000),
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify({
      confirmName: confirmedName,
      ...(confirmManagerHost ? { confirmManagerHost: true } : {}),
    }),
  })
  if (response.status !== 202) {
    if (!response.ok) throw await maintenanceRequestError(response)
    throw new Error('Unexpected reboot response')
  }
}

// A pairing code is short-lived and returned once. Never persist it in a store.
// Retrieve only the public TLS identity of the running Manager.
export async function adminAgentInstallInfo() {
  const response = await adminRequest('/api/v1/admin/agent-install-info', 'GET')
  const result = await readAdminJSON(response)

  const pem = result.certificate_pem
  const sha256 = result.certificate_sha256

  if (
    Object.keys(result).sort().join(',') !== 'certificate_pem,certificate_sha256' ||
    typeof pem !== 'string' ||
    pem.length > 8192 ||
    pem.trimEnd() + '\n' !== pem ||
    !/^-----BEGIN CERTIFICATE-----\n(?:[A-Za-z0-9+/=]+\n)+-----END CERTIFICATE-----\n$/.test(pem) ||
    typeof sha256 !== 'string' ||
    sha256.length !== 64 ||
    !/^[0-9a-f]{64}$/.test(sha256)
  ) {
    throw new Error('Invalid Agent installation information')
  }

  return {
    certificatePEM: pem,
    certificateSHA256: sha256,
  }
}

export async function adminCreateAgentPairing(csrfToken) {
  const response = await adminRequest('/api/v1/admin/agent-pairings', 'POST', {
    csrfToken: readCSRF(csrfToken),
  })
  const result = await readAdminJSON(response)
  if (response.status !== 201 || typeof result.code !== 'string' ||
      !csrfPattern.test(result.code) || typeof result.expires_at !== 'string' ||
      !Number.isFinite(Date.parse(result.expires_at)) ||
      typeof result.tracking_id !== 'string' ||
      !/^[0-9a-f]{64}$/.test(result.tracking_id)) {
    throw new Error('Invalid Agent pairing response')
  }
  return {
    code: result.code,
    expiresAt: result.expires_at,
    trackingId: result.tracking_id,
  }
}

// Read-only pairing status, protected by administrator session and CSRF.
export async function adminAgentPairingStatus(trackingId, csrfToken, signal) {
  if (typeof trackingId !== 'string' ||
      !/^[0-9a-f]{64}$/.test(trackingId)) {
    throw new Error('Invalid Agent pairing tracking identifier')
  }

  const response = await adminRequest(
    '/api/v1/admin/agent-pairings/status', 'POST', {
      csrfToken: readCSRF(csrfToken),
      body: JSON.stringify({ tracking_id: trackingId }),
      signal,
    }
  )

  const result = await readAdminJSON(response)

  if (response.status !== 200 ||
      Object.keys(result).join(',') !== 'status' ||
      !['pending', 'associated', 'unavailable'].includes(result.status)) {
    throw new Error('Invalid Agent pairing status')
  }

  return result.status
}

// Revoke an unused pairing without transmitting the enrollment code.
export async function adminRevokeAgentPairing(trackingId, csrfToken) {
  if (typeof trackingId !== 'string' ||
      trackingId.length !== 64 ||
      !/^[0-9a-f]{64}$/.test(trackingId)) {
    throw new Error('Invalid Agent pairing tracking identifier')
  }

  const response = await adminRequest(
    '/api/v1/admin/agent-pairings/revoke', 'POST', {
      csrfToken: readCSRF(csrfToken),
      body: JSON.stringify({ tracking_id: trackingId }),
      signal: AbortSignal.timeout(15000),
    }
  )

  const result = await readAdminJSON(response)

  if (response.status !== 200 ||
      Object.keys(result).join(',') !== 'status' ||
      !['revoked', 'consumed', 'unavailable'].includes(result.status)) {
    throw new Error('Invalid Agent pairing revocation response')
  }

  return result.status
}

function validMachineConfirmation(id, name) {
  return typeof id === 'string' && /^[A-Za-z0-9_-]{22}$/.test(id) &&
    typeof name === 'string' && /^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$/.test(name)
}

export async function adminStopMachine(id, confirmedName, csrfToken) {
  if (!validMachineConfirmation(id, confirmedName)) throw new Error('Invalid Agent stop confirmation')
  const response = await adminRequest(`/api/v1/admin/machines/${id}/stop`, 'POST', {
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify({ confirmName: confirmedName }),
  })
  if (!response.ok) throw new ApiError(response.status)
  if (response.status !== 202) throw new Error('Unexpected Agent stop response')
}

// Revoke only the Manager registration; the Linux installation is separate.
export async function adminRemoveMachine(id, confirmedName, csrfToken) {
  if (!validMachineConfirmation(id, confirmedName)) {
    throw new Error('Invalid machine removal confirmation')
  }
  const response = await adminRequest(`/api/v1/admin/machines/${id}`, 'DELETE', {
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify({ confirmName: confirmedName }),
  })
  if (!response.ok) throw new ApiError(response.status)
  if (response.status !== 204) throw new Error('Unexpected machine removal response')
}

// Paramètres persistants des sauvegardes automatiques.
export function validateBackupSettings(value) {
  const settings = asRecord(value)
  if (typeof settings.enabled !== 'boolean' ||
      !Number.isInteger(settings.hour) ||
      settings.hour < 0 || settings.hour > 23 ||
      !Number.isInteger(settings.minute) ||
      settings.minute < 0 || settings.minute > 59) {
    throw new Error('Invalid automatic backup settings')
  }
  return {
    enabled: settings.enabled,
    hour: settings.hour,
    minute: settings.minute,
  }
}

// Read-only metadata from the Manager, never sent in the PATCH body.
export function validateBackupSettingsResponse(value) {
  const settings = validateBackupSettings(value)
  if (typeof value.timezone !== 'string' || value.timezone.length === 0 ||
      value.timezone.length > 255 || value.timezone === 'Local' ||
      !/^[A-Za-z0-9_+/-]+$/.test(value.timezone)) {
    throw new Error('Invalid backup time zone')
  }
  return { ...settings, timezone: value.timezone }
}

export async function adminBackupSettings() {
  const response = await adminRequest('/api/v1/admin/backup-settings', 'GET')
  return validateBackupSettingsResponse(await readAdminJSON(response))
}

export async function adminSaveBackupSettings(settings, csrfToken) {
  const input = validateBackupSettings(settings)
  const response = await adminRequest('/api/v1/admin/backup-settings', 'PATCH', {
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify(input),
  })
  return validateBackupSettingsResponse(await readAdminJSON(response))
}



// Manual backup state also reports shared engine availability.
export function validateManualBackupState(value) {
  const s = asRecord(value)
  const invalid = () => {
    throw new Error('Invalid manual backup state')
  }

  if (Object.keys(s).sort().join(',') !==
      'active_type,archive,busy,finished_at,started_at,status' ||
      typeof s.busy !== 'boolean' ||
      !['', 'manual', 'automatic'].includes(s.active_type) ||
      !['idle', 'running', 'success', 'failed'].includes(s.status) ||
      s.busy !== (s.active_type !== '') ||
      (s.status === 'running') !== (s.active_type === 'manual') ||
      typeof s.archive !== 'string' ||
      typeof s.started_at !== 'string' ||
      typeof s.finished_at !== 'string') {
    invalid()
  }

  const timestamp = value =>
    /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(value) &&
    Number.isFinite(Date.parse(value))

  if (s.status === 'idle') {
    if (s.archive || s.started_at || s.finished_at) invalid()
  } else {
    if (!timestamp(s.started_at)) invalid()

    if (s.status === 'running') {
      if (s.archive || s.finished_at) invalid()
    } else {
      if (!timestamp(s.finished_at)) invalid()

      if (s.status === 'success') {
        if (!/^hma-manual-\d{8}-\d{6}-[a-f0-9]{32}\.tar\.gz$/.test(s.archive)) {
          invalid()
        }
      } else if (s.archive) {
        invalid()
      }
    }
  }

  return {
    busy: s.busy,
    active_type: s.active_type,
    status: s.status,
    archive: s.archive,
    started_at: s.started_at,
    finished_at: s.finished_at,
  }
}

export async function adminManualBackupState(signal) {
  const timeout = AbortSignal.timeout(15000)
  const response = await adminRequest(
    '/api/v1/admin/backup-manual', 'GET', {
      signal: signal
        ? AbortSignal.any([signal, timeout])
        : timeout,
    },
  )
  return validateManualBackupState(await readAdminJSON(response))
}

export async function adminStartManualBackup(csrfToken) {
  const response = await adminRequest(
    '/api/v1/admin/backup-manual', 'POST', {
      csrfToken: readCSRF(csrfToken),
      signal: AbortSignal.timeout(15000),
    },
  )

  if (response.status !== 202) {
    if (!response.ok) throw new ApiError(response.status)
    throw new Error('Unexpected manual backup response')
  }

  const state = validateManualBackupState(await readAdminJSON(response))

  if (state.status !== 'running' ||
      state.active_type !== 'manual') {
    throw new Error('Invalid manual backup acceptance')
  }

  return state
}


const backupArchivePatterns = {
  automatic: /^hma-auto-[0-9]{8}-[0-9]{6}\.tar\.gz$/,
  manual: /^hma-manual-[0-9]{8}-[0-9]{6}-[a-f0-9]{32}\.tar\.gz$/,
}

function validBackupArchiveName(name, type) {
  return typeof name === 'string' &&
    (type === 'automatic' || type === 'manual') &&
    !/[\s/\\]/.test(name) &&
    backupArchivePatterns[type].test(name)
}

function validBackupTimestamp(value) {
  return typeof value === 'string' &&
    /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(value) &&
    Number.isFinite(Date.parse(value))
}

function validateBackupResult(value, type) {
  const result = asRecord(value)

  const invalid = () => {
    throw new Error('Invalid backup result')
  }

  if (
    Object.keys(result).sort().join(',') !==
      'archive,finished_at,started_at,status' ||
    !['idle', 'running', 'success', 'failed', 'interrupted']
      .includes(result.status) ||
    typeof result.archive !== 'string' ||
    typeof result.started_at !== 'string' ||
    typeof result.finished_at !== 'string'
  ) {
    invalid()
  }

  if (result.status === 'idle') {
    if (
      result.archive ||
      result.started_at ||
      result.finished_at
    ) invalid()
  } else {
    if (!validBackupTimestamp(result.started_at)) invalid()

    if (
      result.status === 'running' ||
      result.status === 'interrupted'
    ) {
      if (result.archive || result.finished_at) invalid()
    } else {
      if (!validBackupTimestamp(result.finished_at)) invalid()

      if (result.status === 'success') {
        if (!validBackupArchiveName(result.archive, type)) {
          invalid()
        }
      } else if (result.archive) {
        invalid()
      }
    }
  }

  return {
    status: result.status,
    archive: result.archive,
    started_at: result.started_at,
    finished_at: result.finished_at,
  }
}

export function validateBackupResults(value) {
  const results = asRecord(value)

  if (
    Object.keys(results).sort().join(',') !==
      'automatic,manual,metadata_ok' ||
    typeof results.metadata_ok !== 'boolean'
  ) {
    throw new Error('Invalid backup results response')
  }

  return {
    automatic: validateBackupResult(
      results.automatic, 'automatic',
    ),
    manual: validateBackupResult(
      results.manual, 'manual',
    ),
    metadata_ok: results.metadata_ok,
  }
}

export function validateBackupArchives(value) {
  if (!Array.isArray(value)) {
    throw new Error('Invalid backup inventory response')
  }

  const names = new Set()

  return value.map(value => {
    const entry = asRecord(value)

    if (
      Object.keys(entry).sort().join(',') !==
        'modified_at,name,size,type' ||
      !validBackupArchiveName(entry.name, entry.type) ||
      !validBackupTimestamp(entry.modified_at) ||
      !Number.isSafeInteger(entry.size) ||
      entry.size <= 0 ||
      names.has(entry.name)
    ) {
      throw new Error('Invalid backup inventory entry')
    }

    names.add(entry.name)

    return {
      name: entry.name,
      type: entry.type,
      modified_at: entry.modified_at,
      size: entry.size,
    }
  })
}

function backupReadSignal(signal) {
  const timeout = AbortSignal.timeout(15000)

  return signal
    ? AbortSignal.any([signal, timeout])
    : timeout
}

export async function adminBackupResults(signal) {
  const response = await adminRequest(
    '/api/v1/admin/backup-results', 'GET', {
      signal: backupReadSignal(signal),
    },
  )

  return validateBackupResults(
    await readAdminJSON(response),
  )
}

export async function adminBackupArchives(signal) {
  const response = await adminRequest(
    '/api/v1/admin/backup-archives', 'GET', {
      signal: backupReadSignal(signal),
    },
  )

  if (!response.ok) {
    throw new ApiError(response.status)
  }

  return validateBackupArchives(await response.json())
}

// A relative, validated URL allows the browser to stream
// the archive directly using its existing HTTPS session.
export function backupArchiveDownloadURL(name) {
  if (
    !validBackupArchiveName(name, 'automatic') &&
    !validBackupArchiveName(name, 'manual')
  ) {
    throw new Error('Invalid backup archive name')
  }

  return '/api/v1/admin/backup-archives/' +
    encodeURIComponent(name)
}

export async function adminRestoreStatus(signal) {
  const response = await adminRequest('/api/v1/admin/restore', 'GET', {
    signal: backupReadSignal(signal),
  })
  const result = await readAdminJSON(response)

  if (!['idle', 'queued', 'success', 'failed', 'interrupted', 'unknown']
    .includes(result.status)) {
    throw new Error('Invalid restore status')
  }

  return result.status
}

export async function adminStartRestore(source, csrfToken) {
  let path = '/api/v1/admin/restore'
  let body

  if (typeof source === 'string') {
    if (!validBackupArchiveName(source, 'automatic') &&
        !validBackupArchiveName(source, 'manual')) {
      throw new Error('Invalid restore archive name')
    }

    path += '?archive=' + encodeURIComponent(source)
  } else if (source instanceof Blob && source.size > 0) {
    body = source
  } else {
    throw new Error('Invalid restore archive')
  }

  const response = await adminRequest(path, 'POST', {
    body,
    csrfToken: readCSRF(csrfToken),
    contentType: 'application/gzip',
    confirmRestore: true,
    signal: AbortSignal.timeout(315000),
  })

  const result = await readAdminJSON(response)

  if (response.status !== 202 || result.status !== 'queued') {
    throw new Error('Restore acceptance not confirmed')
  }

  return result.status
}

export async function waitForRestoreResult({
  read = adminRestoreStatus,
  pause = ms => new Promise(resolve => setTimeout(resolve, ms)),
  timeout = 300000,
} = {}) {
  const deadline = Date.now() + timeout

  while (Date.now() < deadline) {
    await pause(2000)

    try {
      const status = await read()
      if (['success', 'failed', 'interrupted'].includes(status)) {
        return status
      }
    } catch (err) {
      // Historical sessions are invalidated during restoration.
      // Only a validated initiating session may be preserved.
      // If continuity is unavailable, normal sign-in is required.
      if (err instanceof ApiError && err.status === 401) {
        return 'reconnect'
      }
    }
  }

  return 'timeout'
}

export function validateAPTSettings(value) {
  const settings = asRecord(value)
  if (typeof settings.refresh_enabled !== 'boolean' ||
      ![6, 12, 24, 48].includes(settings.refresh_every_hours) ||
      ![1, 3, 6].includes(settings.read_every_hours)) {
    throw new Error('Invalid APT settings')
  }
  return {
    refresh_enabled: settings.refresh_enabled,
    refresh_every_hours: settings.refresh_every_hours,
    read_every_hours: settings.read_every_hours,
  }
}

export function sameAPTSettings(a, b) {
  return !!a && !!b &&
    a.refresh_enabled === b.refresh_enabled &&
    a.refresh_every_hours === b.refresh_every_hours &&
    a.read_every_hours === b.read_every_hours
}

export async function adminAPTSettings() {
  const response = await adminRequest('/api/v1/admin/apt-settings', 'GET')
  return validateAPTSettings(await readAdminJSON(response))
}

export async function adminSaveAPTSettings(settings, csrfToken) {
  const input = validateAPTSettings(settings)
  const response = await adminRequest('/api/v1/admin/apt-settings', 'PATCH', {
    csrfToken: readCSRF(csrfToken),
    body: JSON.stringify(input),
  })
  return validateAPTSettings(await readAdminJSON(response))
}

const upgradeVersionPattern = /^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)|dev\.[1-9][0-9]*)$/

function validUpgradeVersion(version) {
  return typeof version === 'string' &&
    version.length <= 40 &&
    upgradeVersionPattern.test(version)
}

export function readUpgradeState(value) {
  const state = asRecord(value)
  if (typeof state.capable !== 'boolean' ||
      !['not_requested', 'pending', 'accepted', 'completed',
        'failed', 'expired', 'unknown'].includes(state.status) ||
      !(state.available_version === '' ||
        validUpgradeVersion(state.available_version)) ||
      !(state.version === undefined || validUpgradeVersion(state.version))) {
    throw new Error('Invalid Agent upgrade state')
  }

  return {
    capable: state.capable,
    status: state.status,
    version: state.version ?? '',
    availableVersion: state.available_version,
  }
}

export function canRequestAgentUpgrade(machine, state) {
  return Boolean(machine?.connected &&
    !machine.stopRequestedAt &&
    machine.agentVersion &&
    state?.capable &&
    state.availableVersion &&
    state.availableVersion !== machine.agentVersion &&
    !['pending', 'accepted'].includes(state.status))
}

export async function adminMachineUpgrade(id) {
  if (!aptRefreshIDPattern.test(id)) {
    throw new Error('Invalid Agent identity')
  }

  const response = await adminRequest(
    `/api/v1/admin/machines/${id}/upgrade`, 'GET', {
      signal: AbortSignal.timeout(15000),
    })

  return readUpgradeState(await readAdminJSON(response))
}

export async function adminRequestAgentUpgrade(id, version, csrfToken) {
  if (!aptRefreshIDPattern.test(id) || !validUpgradeVersion(version)) {
    throw new Error('Invalid Agent upgrade request')
  }

  const response = await adminRequest(
    `/api/v1/admin/machines/${id}/upgrade`, 'POST', {
      signal: AbortSignal.timeout(15000),
      csrfToken: readCSRF(csrfToken),
      body: JSON.stringify({ version }),
    })

  if (response.status !== 202) {
    throw await maintenanceRequestError(response)
  }
}
