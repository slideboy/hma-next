// The Manager supplies the restriction for each operation family. The browser
// does not infer a lock from connectivity, version, or local operation states.
const hostBusy = 'manager_host_busy'
const remoteBusy = 'remote_maintenance_busy'

export function readMaintenanceGuard(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null
  const { refresh, interruptive } = value
  if (refresh === hostBusy && interruptive === hostBusy ||
      refresh === '' && (interruptive === '' || interruptive === remoteBusy)) {
    return { refresh, interruptive }
  }
  return null
}

export function maintenanceGuardError(error) {
  return error?.status === 409 && [hostBusy, remoteBusy].includes(error.code)
    ? error.code : null
}

// Missing/invalid state must not be interpreted as permission. A refusal is
// associated with its machine and retained until a fresh inventory is read.
export function maintenanceGuardReason(machine, family, inventoryError, refusal) {
  const guard = readMaintenanceGuard(machine?.maintenanceGuard)
  if (inventoryError || !guard) return 'maintenanceGuard.unavailable'
  const code = refusal?.id === machine.id &&
    (refusal.code === hostBusy || family === 'interruptive' && refusal.code === remoteBusy)
    ? refusal.code : guard[family]
  return code ? 'maintenanceGuard.' + code : ''
}
