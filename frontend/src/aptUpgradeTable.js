// A05: presentation only. Never change the original inventory or plan.
// A security origin belongs to a specific candidate, not just a package name.
export function aptUpgradeTable(inventory, plan, compatible) {
  const operations = Array.isArray(plan?.operations) ? plan.operations : []
  const fallback = { merged: false, rows: operations, countDifference: null }
  if (!compatible || !Array.isArray(plan?.operations) ||
      !Number.isSafeInteger(inventory?.updates) || inventory.updates < 0) return fallback

  const upgrades = operations.filter(op => op.action === 'upgrade')
  if (inventory.updates !== upgrades.length) {
    return { ...fallback, countDifference: { candidates: inventory.updates, upgrades: upgrades.length } }
  }
  const candidates = inventory.packages ?? (inventory.updates === 0 ? [] : null)
  if (!Array.isArray(candidates) || candidates.length !== inventory.updates) return fallback

  const byName = new Map()
  for (const candidate of candidates) {
    if (typeof candidate?.name !== 'string' || !candidate.name || byName.has(candidate.name)) return fallback
    byName.set(candidate.name, candidate)
  }
  const seen = new Set()
  for (const op of upgrades) {
    const candidate = byName.get(op.name)
    if (!candidate || seen.has(op.name) ||
        typeof op.currentVersion !== 'string' || !op.currentVersion ||
        typeof op.targetVersion !== 'string' || !op.targetVersion ||
        op.currentVersion !== candidate.installedVersion ||
        op.targetVersion !== candidate.availableVersion) return fallback
    seen.add(op.name)
  }
  if (seen.size !== byName.size) return fallback

  return {
    merged: true,
    rows: operations.map(op => ({
      ...op,
      security: op.action === 'upgrade' ? byName.get(op.name).security ?? null : null,
    })),
    countDifference: null,
  }
}
