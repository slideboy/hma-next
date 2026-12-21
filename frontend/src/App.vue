<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AdminLoginPage from './AdminLoginPage.vue'
import AdminSetupPage from './AdminSetupPage.vue'
import SectionHeading from './SectionHeading.vue'
import OverviewPage from './OverviewPage.vue'
import MachinesPage from './MachinesPage.vue'
import AgentUpgrade from './AgentUpgrade.vue'
import MaintenancePage from './MaintenancePage.vue'
import MaintenanceProgress from './MaintenanceProgress.vue'
import { activeMaintenanceOperations, postInstallReportsPending, refreshSuccessNeedsInventory, isTemporaryManagerError, isExplicitRebootRefusal, rebootFollowup, rebootAttemptResult } from './maintenanceProgress.js'
import SettingsPage from './SettingsPage.vue'
import BackupsPage from './BackupsPage.vue'
import ManagerHostMark from './ManagerHostMark.vue'
import { maintenanceGuardReason, maintenanceGuardError } from './maintenanceGuard.js'
import { aptRefreshSchedule, aptReadSchedule } from './maintenanceSchedule.js'
import { parseNavigation, navigationHash, resolveNavigation } from './navigation.js'
import { language, t } from './i18n.js'
import { aptUpgradeTable } from './aptUpgradeTable.js'
import { adminStartRestore, waitForRestoreResult } from './adminAuth.js'
import { supportsDebianAPT, machineLabel, presentAgentMachine, formatUptime, rebootCompletedForInstall, rebootJustifiedAfterInstall, systemRebootKey, maintenanceRebootKey, aptCacheMessageKey, kernelRestartRecommended, maintenanceStatusTone, aptPlanDisplay } from './machinePresentation.js'
import { adminAPTSettings, adminSetupRequired, adminLogout, adminRenewCSRF, adminSession, adminManagerVersion, adminMachines, adminMachineMaintenance, adminMachineAPTRefresh, adminRequestAPTRefresh, adminMachineAPTInstall, adminRequestAPTInstall, adminMachineAPTAutoremove, adminRequestAPTAutoremove, adminMachineReboot, adminRequestMachineReboot, adminRemoveMachine, ApiError } from './adminAuth.js'

const phase = ref('checking')
const session = ref(null)
const logoutPending = ref(false)
const restoreProgress = ref('')
const restoreCanReconnect = ref(false)
const restoreNotice = ref('')
let authGeneration = 0
let mounted = true
let inventoryGeneration = 0
let inventoryTimer = null
const machineRecords = ref([])
const inventoryKnown = ref(false)
const inventoryLoading = ref(false)
const inventoryError = ref(false)
const inventoryNow = ref(Date.now() / 1000)
const fleetRefusal = ref(null)
const machines = computed(() => machineRecords.value.map((record) => presentAgentMachine(record, inventoryNow.value)))

function stopInventory() {
  ++inventoryGeneration
  if (inventoryTimer !== null) window.clearInterval(inventoryTimer)
  inventoryTimer = null
  machineRecords.value = []
  fleetRefusal.value = null
  inventoryKnown.value = false
  inventoryLoading.value = false
  inventoryError.value = false
  clearMachineMaintenance()
  upgradeContext.value = null
}

async function refreshInventory(refreshDetails = true) {
  if (!mounted || phase.value !== 'authenticated' || inventoryLoading.value) return
  const generation = inventoryGeneration
  const refusalAtStart = fleetRefusal.value
  inventoryNow.value = Date.now() / 1000
  inventoryLoading.value = true
  try {
    const records = await adminMachines()
    if (!mounted || generation !== inventoryGeneration) return
    machineRecords.value = records
    if (fleetRefusal.value === refusalAtStart) fleetRefusal.value = null
    inventoryKnown.value = true
    inventoryError.value = false
    syncNavigation()
    // Refresh only the open Debian detail, not every machine in the fleet.
    if (refreshDetails && page.value === 'maintenance' && machine.value && supportsDebianAPT(machine.value)) {
      void refreshMachineMaintenance(machine.value.id)
      void refreshAPTRefresh(machine.value.id)
      void refreshAPTInstall(machine.value.id)
      void refreshCleanup(machine.value.id)
      void refreshReboot(machine.value.id)
      void refreshMaintenancePolicy()
    }
  } catch (error) {
    if (!mounted || generation !== inventoryGeneration) return
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
      return
    }
    inventoryError.value = error
  } finally {
    if (mounted && generation === inventoryGeneration) inventoryLoading.value = false
  }
}

function startInventory() {
  stopInventory()
  void refreshInventory()
  let ticks = 0
  inventoryTimer = window.setInterval(() => {
    ticks = (ticks + 1) % 4
    if (page.value !== 'maintenance' || ticks === 0) {
      void refreshInventory()
    } else {
      void refreshInventory(false)
    }
  }, 5_000)
}

function authenticationLost() {
  if (phase.value === 'restoring') return
  ++authGeneration
  resetRemoval()
  stopInventory()
  session.value = null
  phase.value = 'signed-out'
}

async function restoreSession() {
  const generation = ++authGeneration
  resetRemoval()
  stopInventory()
  phase.value = 'checking'
  session.value = null
  try {
    const current = await adminSession()
    if (!mounted || generation !== authGeneration) return
    const csrf = await adminRenewCSRF()
    if (!mounted || generation !== authGeneration) return
    session.value = { expiresAt: current.expiresAt, csrfToken: csrf.csrfToken }
    phase.value = 'authenticated'
    startInventory()
  } catch (error) {
    if (!mounted || generation !== authGeneration) return
    if (error instanceof ApiError && error.status === 401) {
      try {
        const required = await adminSetupRequired()
        if (mounted && generation === authGeneration) phase.value = required ? 'setup' : 'signed-out'
      } catch {
        if (mounted && generation === authGeneration) phase.value = 'unavailable'
      }
    } else phase.value = 'unavailable'
  }
}

async function startRestore(source) {
  if (phase.value !== 'authenticated' || !session.value) return

  const csrf = session.value.csrfToken
  const generation = ++authGeneration

  restoreNotice.value = ''
  restoreProgress.value = 'restore.preparing'
  restoreCanReconnect.value = false

  stopInventory()
  phase.value = 'restoring'
  session.value = null

  try {
    await adminStartRestore(source, csrf)

    if (!mounted || generation !== authGeneration) return

    restoreProgress.value = 'restore.restarting'

    const result = await waitForRestoreResult()

    if (!mounted || generation !== authGeneration) return

    if (result === 'timeout') {
      restoreProgress.value = 'restore.timeout'
      restoreCanReconnect.value = true
      return
    }

    await restoreSession()
  } catch (err) {
    if (!mounted || generation !== authGeneration) return

    const status = err instanceof ApiError ? err.status : 0

    if ([400, 401, 403, 404, 409, 413, 415, 422].includes(status)) {
      restoreNotice.value = status === 409
        ? 'restore.busy'
        : status === 422
          ? 'restore.invalidArchive'
          : 'restore.refused'

      await restoreSession()
    } else {
      // An uncertain response is not proof of failure.
      // Never send the destructive request again automatically.
      restoreProgress.value = 'restore.uncertain'
      restoreCanReconnect.value = true
    }
  }
}

function loggedIn(result) {
  ++authGeneration
  session.value = result
  phase.value = 'authenticated'
  startInventory()
}

async function signOut() {
  if (logoutPending.value || !session.value) return
  logoutPending.value = true
  const generation = ++authGeneration
  try {
    await adminLogout(session.value.csrfToken)
    if (!mounted || generation !== authGeneration) return
    resetRemoval()
    stopInventory()
    session.value = null
    phase.value = 'signed-out'
    navigate({ page: 'overview' }, true)
  } catch {
    // A failed request is not proof of server-side session revocation.
    if (mounted && generation === authGeneration) await restoreSession()
  } finally {
    logoutPending.value = false
  }
}

async function refreshManagerVersion() {
  try {
    const version = await adminManagerVersion()
    if (mounted) managerVersion.value = version
  } catch {
    // An unreachable or older Manager must not cause a fictitious version.
    if (mounted) managerVersion.value = null
  }
}

onMounted(() => {
  window.addEventListener('popstate', syncNavigation)
  window.addEventListener('hashchange', syncNavigation)
  syncNavigation()
  void restoreSession()
  void refreshManagerVersion()
})
onBeforeUnmount(() => {
  window.removeEventListener('popstate', syncNavigation)
  window.removeEventListener('hashchange', syncNavigation)
  mounted = false
  ++authGeneration
  stopInventory()
  session.value = null
})

const page = ref('overview')
const mainArea = ref(null)
const selectedId = ref(null)
const maintenanceTab = ref('upgrade')
const maintenanceReturnPage = ref('detail')
const maintenanceBackPage = computed(() => maintenanceReturnPage.value === 'maintenance-list' ? 'maintenance-list' : 'machines')
const maintenanceReturnLabel = computed(() => maintenanceBackPage.value === 'maintenance-list' ? t('breadcrumb.backMaintenance') : t('breadcrumb.backMachines'))
const machine = computed(() => machines.value.find((item) => item.id === selectedId.value) ?? null)
function fleetBlock(target, family) {
  return maintenanceGuardReason(target, family, inventoryError.value, fleetRefusal.value)
}
const fleetRefreshBlock = computed(() => fleetBlock(machine.value, 'refresh'))
const fleetInterruptiveBlock = computed(() => fleetBlock(machine.value, 'interruptive'))

function handleFleetRefusal(id, code) {
  fleetRefusal.value = { id, code }
  void refreshInventory(false)
}

function consumeFleetRefusal(error, id) {
  const code = maintenanceGuardError(error)
  if (!code) return false
  handleFleetRefusal(id, code)
  return true
}
const upgradeContext = ref(null)
const upgradeSlot = ref(null)

const upgradeMachine = computed(() => {
  const target = upgradeContext.value
  if (target) {
    return machines.value.find(item => item.id === target.id) ?? target
  }
  return page.value === 'detail' ? machine.value : null
})

const upgradeInlineTarget = computed(() =>
  page.value === 'detail' && machine.value &&
  machine.value.id === upgradeMachine.value?.id
    ? upgradeSlot.value : null)

function setUpgradeContext(target) {
  upgradeContext.value = target
}

const maintenanceState = ref(null)
const maintenanceLoading = ref(false)
const maintenanceReadError = ref(false)
let maintenanceGeneration = 0

const maintenancePolicy = ref(null)
const maintenancePolicyLoading = ref(false)
let maintenancePolicyGeneration = 0

const aptRefreshState = ref(null)
const aptRefreshLoading = ref(false)
const aptRefreshReadError = ref(false)
const aptRefreshSending = ref(false)
const aptRefreshActionError = ref(false)
let aptRefreshGeneration = 0

const aptInstallState = ref(null)
const aptInstallLoading = ref(false)
const aptInstallReadError = ref(false)
const aptInstallSending = ref(false)
const aptInstallActionError = ref(false)
let aptInstallGeneration = 0
const aptInstallDialog = ref(null)
const aptInstallConfirmation = ref(null)

const cleanupState = ref(null)
const cleanupLoading = ref(false)
const cleanupReadError = ref(false)
const cleanupSending = ref(false)
const cleanupActionError = ref(false)
const cleanupDialog = ref(null)
const cleanupConfirmation = ref(null)
let cleanupGeneration = 0
const cleanupBusy = computed(() => cleanupSending.value || !!cleanupReadError.value ||
  ['pending', 'sent'].includes(cleanupState.value?.status) ||
  (cleanupState.value?.status === 'unknown' && !cleanupState.value?.capable))

const rebootState = ref(null)
const rebootLoading = ref(false)
const rebootReadError = ref(false)
const rebootSending = ref(false)
const rebootActionError = ref(false)
const rebootAttempt = ref(null)
let rebootCommandGeneration = 0

const rebootFollowupState = computed(() =>
  rebootFollowup(rebootState.value, rebootAttempt.value, inventoryNow.value))

const rebootTracking = computed(() => rebootFollowupState.value.active)
const rebootOverdue = computed(() => rebootFollowupState.value.overdue)

const rebootWaiting = computed(() =>
  rebootState.value?.status === 'accepted' &&
  !rebootAttempt.value &&
  !rebootOverdue.value &&
  rebootState.value.requestedAt > 0 &&
  inventoryNow.value - rebootState.value.requestedAt >= 60)

const rebootReconnect = computed(() =>
  page.value === 'maintenance' &&
  machine.value?.managerHost === true &&
  rebootTracking.value && !rebootOverdue.value &&
  !rebootSending.value &&
  (rebootAttempt.value?.transport ||
    [inventoryError.value, maintenanceReadError.value,
      aptRefreshReadError.value, aptInstallReadError.value,
      rebootReadError.value].some(isTemporaryManagerError)))

const rebootWarning = computed(() =>
  Boolean(rebootOverdue.value || rebootActionError.value ||
    (rebootReadError.value &&
      !(rebootReconnect.value && isTemporaryManagerError(rebootReadError.value)))))

let rebootGeneration = 0
const rebootDialog = ref(null)
const rebootConfirmation = ref(null)

// Keep the normal fleet refresh unchanged.
// Poll only the active operation of the selected maintenance page.
const activeOperations = computed(() =>
  activeMaintenanceOperations(
    aptRefreshState.value,
    aptInstallState.value,
    rebootState.value,
    rebootAttempt.value
  )
)

const activeMaintenanceMachineId = computed(() =>
  phase.value === 'authenticated' &&
  !!session.value &&
  !logoutPending.value &&
  page.value === 'maintenance' &&
  supportsDebianAPT(machine.value) &&
  (activeOperations.value.length > 0 || ['pending', 'sent'].includes(cleanupState.value?.status))
    ? machine.value.id : null
)

watch(activeMaintenanceMachineId, (id, previousId, onCleanup) => {
  if (!id) return

  const timer = window.setInterval(() => {
    if (!mounted || activeMaintenanceMachineId.value !== id) return

    const active = activeOperations.value
    if (['pending', 'sent'].includes(cleanupState.value?.status)) void refreshCleanup(id)

    if (active.includes('refresh') && !aptRefreshSending.value) {
      void refreshAPTRefresh(id)
    }

    if (active.includes('install') && !aptInstallSending.value) {
      void refreshAPTInstall(id)
    }

    if (active.includes('reboot') && !rebootSending.value) {
      void refreshReboot(id)
    }
  }, 3000)

  onCleanup(() => window.clearInterval(timer))
})

const rebootDone = computed(() =>
  rebootCompletedForInstall(aptInstallState.value, rebootState.value))
const rebootDisplayStatus = computed(() =>
  rebootState.value?.status === 'completed' && !rebootDone.value
    ? 'not_requested' : rebootState.value?.status)

const rebootJustified = computed(() =>
  rebootJustifiedAfterInstall(machine.value, aptInstallState.value, inventoryNow.value))

const rebootEligible = computed(() => !fleetInterruptiveBlock.value && !cleanupBusy.value && !rebootDone.value && rebootJustified.value &&
  !rebootAttempt.value &&
  rebootState.value?.capable === true &&
  ['not_requested', 'expired', 'completed', 'busy', 'failed'].includes(rebootState.value?.status) &&
  aptRefreshState.value?.status !== 'pending' &&
  !inventoryError.value && !aptInstallReadError.value &&
  !aptRefreshReadError.value && !rebootReadError.value &&
  !aptRefreshSending.value && !aptInstallSending.value &&
  !rebootSending.value)

const rebootReady = computed(() =>
  rebootEligible.value && !rebootLoading.value)

async function refreshReboot(id) {
  if (rebootLoading.value || rebootSending.value || phase.value !== 'authenticated') return
  const generation = ++rebootGeneration
  rebootLoading.value = true
  try {
    const state = await adminMachineReboot(id)
    if (!mounted || generation !== rebootGeneration || selectedId.value !== id || page.value !== 'maintenance') return
    const previous = rebootState.value
    rebootState.value = state
    rebootReadError.value = false

    const result = rebootAttemptResult(
      rebootAttempt.value, state, Date.now() / 1000)

    if (result === 'observed') {
      rebootAttempt.value = null
      rebootActionError.value = false
    } else if (result === 'unconfirmed') {
      rebootAttempt.value = null
      rebootActionError.value = 'machineMaint.reboot.error'
    } else if (rebootAttempt.value) {
      rebootAttempt.value.transport = false
    }

    if (state.status === 'completed' &&
        (previous?.status !== 'completed' ||
         previous?.requestedAt !== state.requestedAt)) {
      void refreshInventory()
    }
  } catch (error) {
    if (!mounted || generation !== rebootGeneration) return
    if (error instanceof ApiError && error.status === 401) { authenticationLost(); return }
    rebootReadError.value = error
  } finally {
    if (mounted && generation === rebootGeneration) rebootLoading.value = false
  }
}

const rebootConfirmEligible = computed(() => {
  const confirmation = rebootConfirmation.value
  const target = machine.value
  const install = aptInstallState.value
  return !!confirmation && !!target && !!install &&
    phase.value === 'authenticated' && !!session.value &&
    page.value === 'maintenance' &&
    maintenanceTab.value === 'upgrade' &&
    !logoutPending.value && !inventoryError.value &&
    !aptInstallReadError.value &&
    !aptInstallSending.value && !aptRefreshSending.value &&
    !aptRefreshReadError.value &&
    rebootEligible.value &&
    target.id === confirmation.id &&
    target.displayName === confirmation.name &&
    target.managerHost === confirmation.managerHost &&
    install.operationId === confirmation.operationId &&
    install.finishedAt === confirmation.finishedAt &&
    rebootState.value?.status === confirmation.rebootStatus &&
    rebootState.value?.requestedAt === confirmation.rebootRequestedAt
})

// Actual confirmation remains blocked during existing read operations.
const rebootConfirmReady = computed(() =>
  rebootReady.value &&
  rebootConfirmEligible.value &&
  !aptInstallLoading.value &&
  !aptRefreshLoading.value)

function resetRebootConfirmation() {
  if (rebootDialog.value?.open) rebootDialog.value.close()
  rebootConfirmation.value = null
}

async function requestReboot() {
  const target = machine.value
  const install = aptInstallState.value
  if (!target || !install || !rebootReady.value ||
      !session.value || rebootConfirmation.value) return

  rebootConfirmation.value = {
    id: target.id,
    name: target.displayName,
    managerHost: target.managerHost,
    operationId: install.operationId,
    finishedAt: install.finishedAt,
    rebootStatus: rebootState.value?.status,
    rebootRequestedAt: rebootState.value?.requestedAt,
  }

  const confirmation = rebootConfirmation.value
  await nextTick()

  if (rebootConfirmation.value !== confirmation) return

  if (!rebootDialog.value?.isConnected) {
    resetRebootConfirmation()
    return
  }

  rebootDialog.value.showModal()
}

async function confirmReboot() {
  if (!rebootDialog.value?.open || !rebootConfirmReady.value) return
  const target = machine.value
  resetRebootConfirmation()

  const generation = authGeneration
  const command = ++rebootCommandGeneration

  const isCurrent = () => mounted &&
    generation === authGeneration &&
    command === rebootCommandGeneration &&
    selectedId.value === target.id &&
    page.value === 'maintenance'

  rebootSending.value = true
  rebootActionError.value = false
  rebootAttempt.value = {
    startedAt: Date.now() / 1000,
    previousRequestedAt: rebootState.value?.requestedAt ?? 0,
    transport: false,
  }

  try {
    await adminRequestMachineReboot(
      target.id, target.displayName,
      session.value.csrfToken, target.managerHost)
    void refreshInventory(false)
  } catch (error) {
    if (!isCurrent()) return
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
      return
    }

    if (consumeFleetRefusal(error, target.id)) {
      rebootAttempt.value = null
    } else if (isExplicitRebootRefusal(error)) {
      rebootAttempt.value = null
      rebootActionError.value = 'machineMaint.reboot.refused'
    } else {
      // The Manager may already have recorded the request.
      // Keep tracking without submitting another command.
      rebootAttempt.value.transport = isTemporaryManagerError(error)
    }
  } finally {
    if (isCurrent()) {
      rebootSending.value = false
      void refreshReboot(target.id)
    }
  }
}


function formatAPTRefreshTime(value) {
  if (!Number.isSafeInteger(value) || value <= 0) return '—'
  return new Intl.DateTimeFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', {
    dateStyle: 'short', timeStyle: 'medium',
  }).format(new Date(value * 1000))
}

async function refreshAPTRefresh(id) {
  if (aptRefreshLoading.value || phase.value !== 'authenticated') return
  const generation = ++aptRefreshGeneration
  aptRefreshLoading.value = true
  try {
    const state = await adminMachineAPTRefresh(id)
    if (!mounted || generation !== aptRefreshGeneration ||
        selectedId.value !== id || page.value !== 'maintenance') return
    // Read the latest maintenance report before displaying a new success.
    if (refreshSuccessNeedsInventory(aptRefreshState.value, state)) {
      await refreshMachineMaintenance(id, true)

      if (!mounted || generation !== aptRefreshGeneration ||
          selectedId.value !== id || page.value !== 'maintenance') return
    }

    aptRefreshState.value = state
    aptRefreshReadError.value = false
  } catch (error) {
    if (!mounted || generation !== aptRefreshGeneration) return
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
      return
    }
    aptRefreshReadError.value = error
  } finally {
    if (mounted && generation === aptRefreshGeneration) aptRefreshLoading.value = false
  }
}

async function requestAPTRefresh() {
  const target = machine.value
  if (!target || !supportsDebianAPT(target) || !target.connected || fleetRefreshBlock.value ||
      target.stopRequestedAt || target.stopAcknowledgedAt || cleanupBusy.value ||
      aptRefreshState.value?.capable !== true || aptRefreshReadError.value ||
      aptInstallState.value?.status === 'pending' ||
      !session.value || aptRefreshSending.value || aptRefreshLoading.value ||
      !aptRefreshState.value || aptRefreshState.value.status === 'pending' ||
      rebootTracking.value || rebootSending.value) return
  const generation = authGeneration
  aptRefreshSending.value = true
  aptRefreshActionError.value = false
  try {
    const operationId = await adminRequestAPTRefresh(target.id, session.value.csrfToken)
    if (!mounted || generation !== authGeneration || selectedId.value !== target.id) return
    aptRefreshState.value = { status: 'pending', capable: aptRefreshState.value?.capable === true, operationId, requestedAt: 0, finishedAt: 0 }
    aptRefreshReadError.value = false
    void refreshAPTRefresh(target.id)
    void refreshInventory(false)
  } catch (error) {
    if (!mounted || generation !== authGeneration) return
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
      return
    }
    // A lost browser response does not prove the Manager rejected the order.
    if (!consumeFleetRefusal(error, target.id)) aptRefreshActionError.value = true
    void refreshAPTRefresh(target.id)
  } finally {
    aptRefreshSending.value = false
  }
}

// The install button requires a live Agent, a currently successful simulation
// without removals, and an explicitly provisioned privileged APT helper.
const aptInstallEligible = computed(() => {
  if (fleetInterruptiveBlock.value || cleanupBusy.value) return false
  const plan = maintenanceSimulationPlan.value
  return supportsDebianAPT(machine.value) && machine.value?.connected &&
    maintenanceState.value?.status === 'ok' && maintenanceSimulation.value?.status === 'ok' &&
    maintenanceSimulationMatchesInventory.value && !maintenanceReadError.value &&
    !!plan && /^[0-9a-f]{64}$/.test(maintenanceState.value?.installDigest ?? '') && plan.removals.length === 0 && plan.upgrades.length + plan.installs.length > 0 &&
    aptInstallState.value?.capable === true && !aptInstallReadError.value &&
    !aptInstallSending.value && aptInstallState.value?.status !== 'pending' &&
    (aptInstallState.value?.status === 'not_requested' ||
      (maintenanceState.value?.lastAttemptAt ?? 0) > (aptInstallState.value?.finishedAt ?? 0)) &&
    aptRefreshState.value?.status !== 'pending' &&
    !rebootTracking.value && !rebootSending.value
})

const aptInstallReady = computed(() =>
  aptInstallEligible.value && !aptInstallLoading.value)

async function refreshAPTInstall(id) {
  if (aptInstallLoading.value || phase.value !== 'authenticated') return
  const generation = ++aptInstallGeneration
  aptInstallLoading.value = true
  try {
    const state = await adminMachineAPTInstall(id)
    if (!mounted || generation !== aptInstallGeneration || selectedId.value !== id || page.value !== 'maintenance') return
    aptInstallState.value = state
    aptInstallReadError.value = false
  } catch (error) {
    if (!mounted || generation !== aptInstallGeneration) return
    if (error instanceof ApiError && error.status === 401) { authenticationLost(); return }
    aptInstallReadError.value = error
  } finally {
    if (mounted && generation === aptInstallGeneration) aptInstallLoading.value = false
  }
}

const aptInstallConfirmEligible = computed(() => {
  const confirmation = aptInstallConfirmation.value
  const target = machine.value
  return !!confirmation && !!target &&
    phase.value === 'authenticated' && !!session.value &&
    page.value === 'maintenance' &&
    maintenanceTab.value === 'upgrade' &&
    !logoutPending.value && !inventoryError.value &&
    !aptRefreshSending.value && !rebootSending.value &&
    aptInstallEligible.value &&
    target.id === confirmation.id &&
    target.displayName === confirmation.name &&
    target.managerHost === confirmation.managerHost &&
    maintenanceState.value?.installDigest === confirmation.digest &&
    JSON.stringify(maintenanceSimulationPlan.value) === confirmation.plan
})

// Keep the same confirmation guards during background reads.
const aptInstallConfirmReady = computed(() =>
  aptInstallReady.value &&
  aptInstallConfirmEligible.value &&
  !maintenanceLoading.value)

function resetAPTInstallConfirmation() {
  if (aptInstallDialog.value?.open) aptInstallDialog.value.close()
  aptInstallConfirmation.value = null
}

async function requestAPTInstall() {
  const target = machine.value
  const plan = maintenanceSimulationPlan.value
  if (!target || !plan || !aptInstallReady.value || !session.value ||
      aptInstallConfirmation.value) return

  const confirmation = {
    id: target.id,
    name: target.displayName,
    managerHost: target.managerHost,
    upgrades: plan.upgrades.length,
    installs: plan.installs.length,
    plan: JSON.stringify(plan),
    digest: maintenanceState.value.installDigest,
  }

  aptInstallConfirmation.value = confirmation
  await nextTick()

  if (aptInstallConfirmation.value !== confirmation &&
      aptInstallConfirmation.value?.id !== confirmation.id) return

  if (!aptInstallDialog.value?.isConnected) {
    resetAPTInstallConfirmation()
    return
  }

  aptInstallDialog.value.showModal()
}

async function confirmAPTInstall() {
  if (!aptInstallDialog.value?.open || !aptInstallConfirmReady.value) return
  const target = machine.value
  const digest = aptInstallConfirmation.value.digest
  resetAPTInstallConfirmation()
  const generation = authGeneration
  aptInstallSending.value = true
  aptInstallActionError.value = false
  try {
    const op = await adminRequestAPTInstall(target.id, target.displayName, session.value.csrfToken, target.managerHost, digest)
    if (!mounted || generation !== authGeneration || selectedId.value !== target.id) return
    aptInstallState.value = { ...aptInstallState.value, status: 'pending', operationId: op, requestedAt: 0, finishedAt: 0 }
    void refreshAPTInstall(target.id)
    void refreshInventory(false)
  } catch (error) {
    if (!mounted || generation !== authGeneration) return
    if (error instanceof ApiError && error.status === 401) { authenticationLost(); return }
    if (!consumeFleetRefusal(error, target.id)) aptInstallActionError.value = true
    void refreshAPTInstall(target.id)
  } finally {
    aptInstallSending.value = false
  }
}


function clearMachineMaintenance() {
  resetCleanupConfirmation()
  ++cleanupGeneration
  cleanupState.value = null
  cleanupLoading.value = false
  cleanupReadError.value = false
  cleanupSending.value = false
  cleanupActionError.value = false
  resetAPTInstallConfirmation()
  resetRebootConfirmation()
  ++maintenancePolicyGeneration
  maintenancePolicy.value = null
  maintenancePolicyLoading.value = false
  ++maintenanceGeneration
  maintenanceState.value = null
  maintenanceLoading.value = false
  maintenanceReadError.value = false
  ++aptRefreshGeneration
  aptRefreshState.value = null
  aptRefreshLoading.value = false
  aptRefreshReadError.value = false
  aptRefreshSending.value = false
  aptRefreshActionError.value = false
  ++aptInstallGeneration
  aptInstallState.value = null
  aptInstallLoading.value = false
  aptInstallReadError.value = false
  aptInstallSending.value = false
  aptInstallActionError.value = false
  ++rebootGeneration
  ++rebootCommandGeneration
  rebootAttempt.value = null
  rebootState.value = null
  rebootLoading.value = false
  rebootReadError.value = false
  rebootSending.value = false
  rebootActionError.value = false
}

async function refreshMaintenancePolicy() {
  if (!mounted || phase.value !== 'authenticated' ||
      logoutPending.value || page.value !== 'maintenance' ||
      !supportsDebianAPT(machine.value) ||
      maintenancePolicyLoading.value) return

  const generation = ++maintenancePolicyGeneration
  const id = machine.value.id
  maintenancePolicyLoading.value = true

  try {
    const policy = await adminAPTSettings()
    if (!mounted || generation !== maintenancePolicyGeneration ||
        page.value !== 'maintenance' || selectedId.value !== id) return
    maintenancePolicy.value = policy
  } catch (error) {
    if (!mounted || generation !== maintenancePolicyGeneration) return
    maintenancePolicy.value = null
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
    }
  } finally {
    if (mounted && generation === maintenancePolicyGeneration) {
      maintenancePolicyLoading.value = false
    }
  }
}

async function refreshMachineMaintenance(id, replaceInFlight = false) {
  if ((!replaceInFlight && maintenanceLoading.value) ||
      phase.value !== 'authenticated') return
  const requestGeneration = ++maintenanceGeneration
  maintenanceLoading.value = true
  try {
    const state = await adminMachineMaintenance(id)
    if (!mounted || requestGeneration !== maintenanceGeneration ||
        selectedId.value !== id || page.value !== 'maintenance') return
    maintenanceState.value = state
    maintenanceReadError.value = false
  } catch (error) {
    if (!mounted || requestGeneration !== maintenanceGeneration) return
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
      return
    }
    maintenanceReadError.value = error
  } finally {
    if (mounted && requestGeneration === maintenanceGeneration) maintenanceLoading.value = false
  }
}

const refreshSchedule = computed(() =>
  aptRefreshSchedule(
    maintenancePolicy.value,
    aptRefreshReadError.value ? null : aptRefreshState.value,
    inventoryNow.value
  )
)

const readSchedule = computed(() =>
  aptReadSchedule(
    maintenancePolicy.value,
    maintenanceReadError.value || postInstallReports.value.inventory
      ? null : maintenanceState.value,
    inventoryNow.value
  )
)

function maintenanceFrequency(hours) {
  if (!Number.isSafeInteger(hours) || hours <= 0) return '—'
  return hours === 1
    ? t('common.hourOne')
    : t('common.hours', { count: hours })
}

const refreshPolicyLabel = computed(() => {
  const policy = maintenancePolicy.value
  if (!policy) return '—'
  return t(policy.refresh_enabled
    ? 'settings.enabledF' : 'settings.disabledF') +
    ' · ' + maintenanceFrequency(policy.refresh_every_hours)
})

function maintenanceScheduleLabel(schedule, estimated = false) {
  switch (schedule.status) {
    case 'pending':
      return t('machineMaint.refresh.status.pending')
    case 'due':
      return t(estimated
        ? 'machineMaint.readDueEstimated'
        : 'machineMaint.scheduleDue')
    case 'scheduled':
    case 'estimated':
      return formatAPTRefreshTime(schedule.at)
    default:
      return '—'
  }
}

const maintenanceInventory = computed(() => maintenanceState.value?.inventory ?? null)
const cleanupObservation = computed(() => maintenanceState.value?.autoremove ?? null)
const cleanupPlan = computed(() => cleanupObservation.value?.plan ?? null)
const cleanupCheckedAt = computed(() => {
  const value = cleanupObservation.value?.checkedAt
  if (!value || !Number.isFinite(Date.parse(value))) return '—'
  return new Intl.DateTimeFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', {
    dateStyle: 'short', timeStyle: 'medium',
  }).format(new Date(value))
})
const cleanupCount = computed(() => supportsDebianAPT(machine.value) &&
  machine.value?.connected && !maintenanceReadError.value && maintenanceState.value?.status === 'ok' &&
  cleanupObservation.value?.status === 'ok' && (maintenanceState.value?.lastAttemptAt ?? 0) > 0 &&
  maintenanceState.value.lastAttemptAt <= inventoryNow.value &&
  inventoryNow.value - maintenanceState.value.lastAttemptAt <= 21600
    ? (cleanupPlan.value?.removals.length ?? null) : null)
const cleanupEligible = computed(() => {
  const state = cleanupState.value
  const observed = maintenanceState.value?.lastAttemptAt ?? 0
  return !fleetInterruptiveBlock.value && phase.value === 'authenticated' && !!session.value && !logoutPending.value &&
    page.value === 'maintenance' && maintenanceTab.value === 'cleanup' && !inventoryError.value &&
    cleanupCount.value > 0 && !!cleanupObservation.value?.digest && state?.capable === true &&
    !cleanupBusy.value && !cleanupLoading.value && !maintenanceLoading.value &&
    observed > 0 && observed <= inventoryNow.value && inventoryNow.value - observed <= 21600 &&
    (state.status === 'not_requested' || (state.finishedAt > 0 && observed > state.finishedAt)) &&
    !!aptRefreshState.value && !aptRefreshReadError.value && !aptRefreshLoading.value &&
    aptRefreshState.value.status !== 'pending' && !aptRefreshSending.value &&
    !!aptInstallState.value && !aptInstallReadError.value && !aptInstallLoading.value &&
    aptInstallState.value.status !== 'pending' && !aptInstallSending.value &&
    !!rebootState.value && !rebootReadError.value && !rebootLoading.value && !rebootTracking.value && !rebootSending.value
})
const cleanupConfirmReady = computed(() => {
  const target = machine.value
  const confirmed = cleanupConfirmation.value
  return cleanupEligible.value && !!confirmed && target?.id === confirmed.id &&
    target.displayName === confirmed.name && target.managerHost === confirmed.managerHost &&
    cleanupObservation.value?.digest === confirmed.digest &&
    JSON.stringify(cleanupPlan.value) === confirmed.plan
})
async function refreshCleanup(id) {
  if (cleanupLoading.value || cleanupSending.value || phase.value !== 'authenticated') return
  const generation = ++cleanupGeneration
  cleanupLoading.value = true
  try {
    const state = await adminMachineAPTAutoremove(id)
    if (!mounted || generation !== cleanupGeneration || selectedId.value !== id || page.value !== 'maintenance') return
    cleanupState.value = state
    cleanupReadError.value = false
  } catch (error) {
    if (!mounted || generation !== cleanupGeneration) return
    if (error instanceof ApiError && error.status === 401) { authenticationLost(); return }
    cleanupReadError.value = true
  } finally {
    if (mounted && generation === cleanupGeneration) cleanupLoading.value = false
  }
}
function resetCleanupConfirmation() {
  if (cleanupDialog.value?.open) cleanupDialog.value.close()
  cleanupConfirmation.value = null
}
async function requestCleanup() {
  if (!cleanupEligible.value || cleanupConfirmation.value) return
  const target = machine.value
  cleanupConfirmation.value = { id: target.id, name: target.displayName, managerHost: target.managerHost,
    digest: cleanupObservation.value.digest, plan: JSON.stringify(cleanupPlan.value), count: cleanupCount.value }
  await nextTick()
  if (!cleanupConfirmReady.value || !cleanupDialog.value?.isConnected) {
    resetCleanupConfirmation()
    return
  }
  cleanupDialog.value.showModal()
}
async function confirmCleanup() {
  if (!cleanupDialog.value?.open || !cleanupConfirmReady.value) return
  const confirmed = cleanupConfirmation.value
  const csrf = session.value.csrfToken
  const generation = ++cleanupGeneration
  resetCleanupConfirmation()
  cleanupSending.value = true
  cleanupActionError.value = false
  try {
    const op = await adminRequestAPTAutoremove(confirmed.id, confirmed.name, csrf, confirmed.managerHost, confirmed.digest)
    if (!mounted || generation !== cleanupGeneration || selectedId.value !== confirmed.id || page.value !== 'maintenance') return
    cleanupState.value = { status: 'pending', capable: false, operationId: op, requestedAt: 0, finishedAt: 0 }
    void refreshInventory(false)
  } catch (error) {
    if (!mounted || generation !== cleanupGeneration) return
    if (error instanceof ApiError && error.status === 401) { authenticationLost(); return }
    if (!consumeFleetRefusal(error, confirmed.id)) {
      cleanupActionError.value = true
      cleanupReadError.value = true
    }
  } finally {
    if (mounted && generation === cleanupGeneration) {
      cleanupSending.value = false
      void refreshCleanup(confirmed.id)
    }
  }
}
const maintenanceSimulation = computed(() => maintenanceState.value?.simulation ?? null)
const maintenanceSimulationPlan = computed(() => maintenanceSimulation.value?.plan ?? null)
const maintenanceSimulationMatchesInventory = computed(() => maintenanceSimulation.value?.lastAttemptAt === maintenanceState.value?.lastAttemptAt)
const postInstallReports = computed(() =>
  postInstallReportsPending(
    aptInstallState.value,
    machine.value?.systemReportedAt,
    maintenanceState.value?.lastAttemptAt
  )
)

const aptPlanView = computed(() => aptPlanDisplay({
  machine: machine.value,
  maintenance: maintenanceState.value,
  install: aptInstallState.value,
  nowSeconds: inventoryNow.value,
  readError: maintenanceReadError.value || inventoryError.value,
  installReadError: aptInstallReadError.value,
}))

const aptPlanTitle = computed(() => t(
  aptPlanView.value.mode === 'after'
    ? 'machineMaint.simulation.afterTitle'
    : aptPlanView.value.mode === 'pending'
      ? 'machineMaint.simulation.pendingTitle'
      : 'machineMaint.simulation.title'
))

const aptPlanMessage = computed(() => t(
  aptPlanView.value.mode === 'after'
    ? 'machineMaint.simulation.afterMessage'
    : aptPlanView.value.mode === 'pending'
      ? 'machineMaint.simulation.pendingMessage'
      : 'machineMaint.simulation.readOnly'
))

const maintenanceReboot = computed(() =>
  postInstallReports.value.system
    ? 'machineMaint.progress.systemPending'
    : maintenanceRebootKey(
        machine.value,
        maintenanceState.value,
        maintenanceReadError.value || postInstallReports.value.inventory
      )
)

// Refresh existing reports briefly after a successful installation.
// Never send another maintenance command.
const postInstallSyncKey = computed(() =>
  phase.value === 'authenticated' &&
  !!session.value &&
  !logoutPending.value &&
  page.value === 'maintenance' &&
  supportsDebianAPT(machine.value) &&
  machine.value?.connected &&
  !aptInstallReadError.value &&
  (postInstallReports.value.system || postInstallReports.value.inventory)
    ? machine.value.id + ':' + aptInstallState.value.operationId
    : null
)

watch(postInstallSyncKey, (key, previousKey, onCleanup) => {
  if (!key) return

  let remaining = 10

  const refresh = () => {
    if (!mounted || postInstallSyncKey.value !== key || remaining <= 0) return

    remaining--
    void refreshInventory()

    if (remaining === 0) window.clearInterval(timer)
  }

  const timer = window.setInterval(refresh, 3000)
  onCleanup(() => window.clearInterval(timer))

  refresh()
})
const cacheMessage = computed(() => aptCacheMessageKey(
  aptRefreshState.value,
  maintenanceReadError.value ? null : maintenanceState.value,
))
// A05: never combine independent, historical or inconsistent observations.
const upgradeTable = computed(() => aptUpgradeTable(
  maintenanceInventory.value,
  maintenanceSimulationPlan.value,
  supportsDebianAPT(machine.value) && !aptPlanView.value.historical &&
    !postInstallReports.value.inventory &&
    cacheMessage.value !== 'machineMaint.cacheAfterRefreshPendingRead'
))
// Unknown, failed or disconnected observations are not a current installation count.
const maintenanceNewInstalls = computed(() =>
  supportsDebianAPT(machine.value) && machine.value?.connected && !maintenanceReadError.value &&
  !aptPlanView.value.historical &&
  maintenanceState.value?.status === 'ok' && maintenanceSimulation.value?.status === 'ok' &&
  maintenanceSimulationMatchesInventory.value
    ? (maintenanceSimulationPlan.value?.installs.length ?? null) : null)
const maintenanceSimulationCheckedAt = computed(() => {
  const value = maintenanceSimulation.value?.checkedAt
  if (!value || !Number.isFinite(Date.parse(value))) return '—'
  return new Intl.DateTimeFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', {
    dateStyle: 'short', timeStyle: 'medium',
  }).format(new Date(value))
})
const maintenanceCheckedAt = computed(() => {
  const value = maintenanceInventory.value?.checkedAt
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', {
    dateStyle: 'short', timeStyle: 'medium',
  }).format(date)
})

const removeOpen = ref(false)
const removeConfirmName = ref('')
const removePending = ref(false)
const removeError = ref('')
function resetRemoval() {
  removeOpen.value = false
  removeConfirmName.value = ''
  removeError.value = ''
}
function openRemoval() {
  resetRemoval()
  removeOpen.value = true
}
async function removeMachine() {
  const target = machine.value
  if (removePending.value || !target || !target.removalAllowed ||
      removeConfirmName.value !== target.displayName || !session.value) return
  const generation = authGeneration
  removePending.value = true
  removeError.value = ''
  try {
    await adminRemoveMachine(target.id, target.displayName, session.value.csrfToken)
    if (!mounted || generation !== authGeneration) return
    // Invalidate any inventory request launched before the DELETE completed.
    if (selectedId.value === target.id) selectedId.value = null
    resetRemoval()
    go('machines')
    startInventory()
  } catch (error) {
    if (!mounted || generation !== authGeneration) return
    if (error instanceof ApiError && error.status === 401) {
      authenticationLost()
      return
    }
    removeError.value = error instanceof ApiError && (error.status === 409 || error.status === 404)
      ? t('remove.refused') : t('remove.failed')
    if (error instanceof ApiError && (error.status === 409 || error.status === 404)) void refreshInventory()
  } finally {
    removePending.value = false
  }
}
const managerVersion = ref(null)
const connectedCount = computed(() => machines.value.filter((item) => item.connected).length)
const updateCount = computed(() => {
  const known = machines.value.filter((item) => Number.isFinite(item.updates))
  return known.length ? known.reduce((sum, item) => sum + item.updates, 0) : '—'
})
function navigate(requested, replace = false) {
  const route = resolveNavigation(requested, machines.value,
    inventoryKnown.value && !inventoryError.value)
  const hash = navigationHash(route)
  if (window.location.hash !== hash) {
    if (replace) window.history.replaceState(null, '', hash)
    else window.history.pushState(null, '', hash)
  }
  const returnPage = route.returnPage ?? 'detail'
  if (page.value === route.page && selectedId.value === route.id &&
      maintenanceReturnPage.value === returnPage) return

  resetRemoval()
  if (page.value === 'maintenance' || route.page === 'maintenance') clearMachineMaintenance()
  page.value = route.page
  selectedId.value = route.id
  maintenanceReturnPage.value = returnPage
  if (route.page === 'maintenance') maintenanceTab.value = 'upgrade'
  mainArea.value?.scrollTo({ top: 0, behavior: 'auto' })
  window.scrollTo({ top: 0, behavior: 'auto' })

  // Navigation only reads existing maintenance state; it never sends an order.
  const item = machine.value
  if (route.page === 'maintenance' && supportsDebianAPT(item)) {
    void refreshMachineMaintenance(item.id)
    void refreshAPTRefresh(item.id)
    void refreshAPTInstall(item.id)
    void refreshCleanup(item.id)
    void refreshReboot(item.id)
    void refreshMaintenancePolicy()
  }
}
function syncNavigation() {
  const route = parseNavigation(window.location.hash)

  // Keep the selected detail while its upgrade dialog is open.
  // Never substitute the retained snapshot for live inventory.
  if (route.page === 'detail' &&
      route.id === upgradeContext.value?.id &&
      page.value === 'detail' &&
      selectedId.value === route.id &&
      !machine.value) return

  navigate(route, true)
}
function go(next) {
  navigate({ page: next, id: selectedId.value, returnPage: maintenanceReturnPage.value })
}
function showMachine(item) {
  if (item) navigate({ page: 'detail', id: item.id })
}
function showMaintenance(item) {
  if (!item) return
  if (item.pendingAgent) {
    showMachine(item)
    return
  }
  navigate({ page: 'maintenance', id: item.id,
    returnPage: page.value === 'maintenance-list' ? 'maintenance-list' : 'detail' })
}
function pct(value) {
  return value == null ? '—' : `${new Intl.NumberFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', { maximumFractionDigits: 1 }).format(value)} %`
}
function formatNetworkRate(bytesPerSecond) {
  if (bytesPerSecond == null) return '—'
  const units = language.value === 'fr' ? ['o/s', 'Kio/s', 'Mio/s', 'Gio/s', 'Tio/s'] : ['B/s', 'KiB/s', 'MiB/s', 'GiB/s', 'TiB/s']
  let value = bytesPerSecond
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  const number = new Intl.NumberFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', { maximumFractionDigits: 1 }).format(value)
  return `${number} ${units[unit]}`
}
function formatSystemReportTime(seconds) {
  return new Intl.DateTimeFormat(language.value === 'fr' ? 'fr-FR' : 'en-GB', {
    dateStyle: 'short', timeStyle: 'short',
  }).format(new Date(seconds * 1000))
}
</script>

<template>
  <main v-if="phase === 'checking'" class="auth-state" role="status">
    <span class="auth-state-mark" aria-hidden="true">H</span>
    <p>{{ t('auth.checking') }}</p>
  </main>
  <main v-else-if="phase === 'restoring'" class="auth-state" role="status">
    <span class="auth-state-mark" aria-hidden="true">H</span>
    <h1>{{ t('restore.title') }}</h1>
    <p>{{ t(restoreProgress) }}</p>
    <button v-if="restoreCanReconnect" type="button" @click="restoreSession">
      {{ t('restore.reconnect') }}
    </button>
  </main>
  <AdminSetupPage v-else-if="phase === 'setup'" @authenticated="loggedIn" @initialized="restoreSession" />
  <AdminLoginPage v-else-if="phase === 'signed-out'" @authenticated="loggedIn" />
  <main v-else-if="phase === 'unavailable'" class="auth-state">
    <span class="auth-state-mark" aria-hidden="true">H</span>
    <h1>{{ t('auth.unavailableTitle') }}</h1>
    <p>{{ t('auth.unavailableDescription') }}</p>
    <button type="button" @click="restoreSession">{{ t('auth.retry') }}</button>
  </main>
  <div v-else class="app-shell">
    <aside class="sidebar">
      <button class="brand" type="button" @click="go('overview')" :aria-label="t('nav.overview') + ' HMA Next'">
        <span class="brand-icon">H</span>
        <span><strong>HMA <em>NEXT</em></strong><small>{{ t('app.tagline') }}</small></span>
      </button>
      <nav class="sidebar-nav" :aria-label="t('nav.main')">
        <button :class="{ selected: page === 'overview' }" @click="go('overview')"><svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></svg> {{ t('nav.overview') }}</button>
        <button :class="{ selected: page === 'machines' || page === 'detail' }" @click="go('machines')"><svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="3" width="16" height="7" rx="2"/><rect x="4" y="14" width="16" height="7" rx="2"/><path d="M8 6.5h.01M8 17.5h.01" stroke-width="3"/></svg> {{ t('nav.machines') }}</button>
        <button :class="{ selected: page === 'maintenance-list' || page === 'maintenance' }" @click="go('maintenance-list')"><svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="m10 2-.7 2.5-2.2 1-2.3-1.1-2 3.4 1.9 1.8-.2 2.5L2.5 14l2 3.5 2.5-.7 2.1 1.4L10 21h4l.7-2.5 2.2-1 2.3 1.1 2-3.4-1.9-1.8.2-2.5 1.9-1.9-2-3.5-2.5.7-2.1-1.4L14 2Z"/><circle cx="12" cy="11.5" r="3"/></svg> {{ t('nav.maintenance') }}</button>
        <button :class="{ selected: page === 'backups' }" @click="go('backups')"><svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v11h14V9M9 13h6"/></svg> {{ t('nav.backups') }}</button>
        <button :class="{ selected: page === 'settings' }" @click="go('settings')"><svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 5h16M4 12h16M4 19h16"/><circle cx="9" cy="5" r="2"/><circle cx="16" cy="12" r="2"/><circle cx="8" cy="19" r="2"/></svg> {{ t('nav.settings') }}</button>
      </nav>
      <div class="sidebar-bottom">
        <span class="hairline" aria-hidden="true"></span>
        <div class="sidebar-release"><span>HMA NEXT</span></div>
        <div class="sidebar-versions" :aria-label="t('versions.components')">
          <div><span>Manager</span><strong :title="managerVersion ? '' : t('versions.unknownManager')">{{ managerVersion ?? '—' }}</strong></div>
        </div>
        <button class="sidebar-logout" type="button" :disabled="logoutPending" @click="signOut"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 5H5a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h4M14 7l5 5-5 5m5-5H9"/></svg> {{ t(logoutPending ? 'nav.signingOut' : 'nav.signOut') }}</button>
      </div>
    </aside>

    <main ref="mainArea" class="main-area" :class="{ 'detail-view': page === 'detail', 'inventory-view': page === 'machines', 'maintenance-view': page === 'maintenance-list', 'maintenance-detail-view': page === 'maintenance', 'settings-view': page === 'settings', 'backups-view': page === 'backups' }">
      <div class="corner-decoration" aria-hidden="true"></div>
      <div class="left-decoration" aria-hidden="true"></div>
      <div class="main-container">
        <div class="breadcrumbs">
          <button
            :class="{ 'breadcrumb-return': page === 'detail' || page === 'maintenance' }"
            @click="go(page === 'detail' ? 'machines' : page === 'maintenance' ? maintenanceBackPage : 'overview')"
          ><span v-if="page === 'detail' || page === 'maintenance'" aria-hidden="true">←</span>{{ page === 'overview' ? 'HMA Next' : page === 'detail' ? t('breadcrumb.backMachines') : page === 'maintenance' ? maintenanceReturnLabel : page === 'machines' ? t('breadcrumb.park') : 'HMA Next' }}</button>
          <span>/</span>
          <strong>{{ page === 'overview' ? t('nav.overview') : page === 'detail' || page === 'maintenance' ? machineLabel(machine) : page === 'machines' ? t('nav.machines') : page === 'maintenance-list' ? t('nav.maintenance') : page === 'backups' ? t('nav.backups') : t('nav.settings') }}</strong>
        </div>

        <div v-if="restoreNotice && page === 'backups'"
          class="inventory-feedback" role="alert">
          {{ t(restoreNotice) }}
          <button type="button" @click="restoreNotice = ''">
            {{ t('common.cancel') }}
          </button>
        </div>

        <div v-if="rebootReconnect" class="inventory-feedback" role="status">
          {{ t('machineMaint.reboot.reconnecting') }}
        </div>

        <div v-if="inventoryError && !(rebootReconnect && isTemporaryManagerError(inventoryError)) && inventoryKnown && (!['detail', 'maintenance'].includes(page) || machine)" class="inventory-feedback" role="alert">
          {{ t('machines.loadUnavailable') }}
          <button type="button" :disabled="inventoryLoading" @click="refreshInventory">{{ t('auth.retry') }}</button>
        </div>

        <section v-if="!['settings', 'backups'].includes(page) && (!inventoryKnown || (['detail', 'maintenance'].includes(page) && !machine))" class="inventory-feedback" role="status">
          {{ t(inventoryLoading ? 'machines.loading' : 'machines.loadUnavailable') }}
          <button v-if="inventoryError" type="button" :disabled="inventoryLoading" @click="refreshInventory">{{ t('auth.retry') }}</button>
        </section>

        <template v-else-if="page === 'overview'">
          <OverviewPage :machines="machines" :connected-count="connectedCount" :update-count="updateCount" @select-machine="showMachine" @show-all="go('machines')" />
        </template>

        <template v-else-if="page === 'machines'">
          <MachinesPage :machines="machines" :csrf-token="session.csrfToken" @select-machine="showMachine" @unauthorized="authenticationLost" @associated="refreshInventory" />
        </template>

        <template v-else-if="page === 'maintenance-list'">
          <MaintenancePage :machines="machines" @open-maintenance="showMaintenance" />
        </template>

        <template v-else-if="page === 'detail' && machine">
          <header class="machine-header">
            <div class="machine-identity"><h1>{{ machineLabel(machine) }}</h1><ManagerHostMark v-if="machine.managerHost" /><p>{{ machine.os || t('machines.distributionPending') }} <span>·</span> {{ machine.ip }}</p></div>
            <div class="agent-status">
              <div class="connection-pill" :class="{ offline: !machine.connected || machine.stopAcknowledgedAt > 0 }"><span class="green-dot"></span> {{ t(machine.stopAcknowledgedAt > 0 ? 'detail.agentStopAcknowledged' : machine.pendingAgent ? 'detail.agentPending' : machine.connected ? 'detail.agentConnected' : 'detail.agentDisconnected') }}</div>
              <small class="agent-version">{{ t('detail.agentVersion') }} : <strong>{{ machine.agentVersion ?? '—' }}</strong></small>
              <div ref="upgradeSlot" class="agent-upgrade-slot"></div>
            </div>
          </header>
          <div class="detail-grid">
            <section class="glass hero-card"><div class="hero-notch" aria-hidden="true"></div><h2>{{ t(machine.pendingAgent ? 'detail.awaitingAgent' : machine.updates == null ? 'detail.maintenanceUnknown' : machine.updates === 0 ? 'detail.systemUpToDate' : 'detail.readyMaintenance') }}</h2><div class="updates-line"><strong>{{ machine.updates ?? '—' }}</strong><span><b>{{ t('detail.updatesAvailable') }}</b><small>{{ t('detail.securityCount', { count: machine.security ?? '—' }) }}</small></span></div><button class="primary-button" :disabled="machine.pendingAgent" @click="showMaintenance(machine)"><span>→</span> {{ t('detail.openMaintenance') }}</button></section>
            <div class="system-card-placement">
              <button class="agent-remove-button" type="button" @click="openRemoval">{{ t('remove.open') }}</button>
              <section class="glass system-card">
                <div class="system-row"><span class="system-symbol"><svg viewBox="0 0 32 32" aria-hidden="true"><rect x="8" y="8" width="16" height="16" rx="2"/><rect x="12" y="12" width="8" height="8"/><path d="M12 3v5m8-5v5M12 24v5m8-5v5M3 12h5m-5 8h5m16-8h5m-5 8h5"/></svg></span><div><small>{{ t('detail.kernel') }}</small><strong>{{ machine.kernel }}</strong></div></div>
                <div class="system-row"><span class="system-symbol"><svg viewBox="0 0 32 32" aria-hidden="true"><path d="M16 3 29 10 16 17 3 10 16 3Zm-13 13 13 7 13-7M3 22l13 7 13-7"/></svg></span><div><small>{{ t('detail.architecture') }}</small><strong>{{ machine.arch }}</strong></div></div>
                <div v-if="machine.cpuModel" class="system-row"><span class="system-symbol"><svg viewBox="0 0 32 32" aria-hidden="true"><rect x="8" y="8" width="16" height="16" rx="2"/><path d="M12 3v5m8-5v5M12 24v5m8-5v5M3 12h5m-5 8h5m16-8h5m-5 8h5"/></svg></span><div><small>{{ t('detail.cpuModel') }}</small><strong>{{ machine.cpuModel }}</strong></div></div>
                <div class="system-row"><span class="system-symbol"><svg viewBox="0 0 32 32" aria-hidden="true"><circle cx="16" cy="16" r="12"/><path d="M16 8v9l6 4"/></svg></span><div><small>{{ t('detail.uptime') }}</small><strong>{{ formatUptime(machine.uptimeSeconds, language) }}</strong><small v-if="machine.systemReportedAt" class="system-reported-at">{{ t('detail.systemReadAt', { date: formatSystemReportTime(machine.systemReportedAt) }) }}</small></div></div>
              </section>
            </div>
          </div>
          <SectionHeading :title="t('detail.resources')" />
          <div class="glass resource-panel">
            <div v-for="item in [
              { label: 'CPU', value: machine.cpu },
              { label: t('detail.memory'), value: machine.memory },
              { label: t('detail.disk'), value: machine.disk }
            ]" :key="item.label" class="gauge-block">
              <div class="gauge">
                <svg viewBox="0 0 170 105" aria-hidden="true">
                  <path d="M 20 91 A 65 65 0 0 1 150 91" fill="none" stroke="currentColor" stroke-width="12" stroke-linecap="round"/>
                  <path v-if="item.value != null && item.value > 0" d="M 20 91 A 65 65 0 0 1 150 91" fill="none" stroke="#e8a66f" stroke-width="12" stroke-linecap="round" pathLength="100" :stroke-dasharray="`${Math.min(100, item.value)} 100`"/>
                </svg>
                <strong>{{ pct(item.value) }}</strong>
              </div>
              <span>{{ item.label }}</span>
            </div>
            <div class="network-block"><div><span class="download-arrow">↓</span><strong>{{ formatNetworkRate(machine.networkRxBps) }}</strong></div><div><span class="upload-arrow">↑</span><strong>{{ formatNetworkRate(machine.networkTxBps) }}</strong></div><small>{{ t('detail.network') }}</small></div>
          </div>
          <footer class="detail-footer"><span><svg class="footer-symbol info-icon" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 11v6m0-10v1"/></svg> {{ t('detail.lastMeasures', { date: machine.metricsReportedAt != null ? formatSystemReportTime(machine.metricsReportedAt) : '—' }) }}</span><span><svg class="footer-symbol check-icon" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="m8 12 3 3 5-6"/></svg> {{ t(systemRebootKey(machine)) }}</span></footer>
          <div v-if="removeOpen" class="removal-overlay" @click.self="resetRemoval">
            <section class="glass removal-dialog" role="dialog" aria-modal="true" aria-labelledby="remove-dialog-title" @keydown.esc="resetRemoval">
              <div class="removal-dialog-header">
                <h2 id="remove-dialog-title">{{ t('remove.title') }}</h2>
                <button class="removal-close" type="button" :aria-label="t('remove.close')" @click="resetRemoval">×</button>
              </div>
              <p>{{ t('remove.message', { name: machineLabel(machine) }) }}</p>
              <label for="remove-confirm-name">{{ t('remove.typePrompt') }}</label>
              <input id="remove-confirm-name" v-model="removeConfirmName" type="text" autocomplete="off" spellcheck="false" :placeholder="t('remove.placeholder')" :disabled="removePending" autofocus />
              <small>{{ t('remove.typeHint') }}</small>
              <div class="removal-step">
                <h3>{{ t('remove.uninstallTitle') }}</h3>
                <p>{{ t('remove.uninstallSecurity') }}</p>
                <pre class="removal-command"><code>su -
/usr/local/libexec/hma-next/uninstall-agent.sh</code></pre>
                <small>{{ t('remove.uninstallNote') }}</small>
              </div>
              <div class="removal-step">
                <h3>{{ t('remove.managerTitle') }}</h3>
                <p v-if="machine.stopAcknowledgedAt > 0" class="removal-info">{{ t('remove.stopAcknowledged') }}</p>
                <p v-else-if="machine.stopRequestedAt > 0" class="removal-info">{{ t('remove.stopWaiting') }}</p>
                <div class="removal-status" role="status">
                  <div class="removal-status-content" :class="{ 'removal-status-ready': !inventoryError && machine.removalAllowed }">
                    <svg class="removal-status-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <circle cx="12" cy="12" r="9" />
                      <path v-if="inventoryError" d="M12 7v6m0 4h.01" />
                      <path v-else-if="machine.removalAllowed" d="m8 12 3 3 5-6" />
                      <path v-else d="M12 7v5l3 2" />
                    </svg>
                    <div class="removal-status-text">
                      <strong>{{ t(inventoryError ? 'remove.statusUnavailable' : machine.removalAllowed ? 'remove.statusReady' : 'remove.statusWaiting') }}</strong>
                      <p>{{ t(inventoryError ? 'remove.statusUnavailableHelp' : machine.removalAllowed ? 'remove.managerHelp' : 'remove.waitOffline') }}</p>
                    </div>
                  </div>
                </div>
                <button class="removal-button" type="button" :disabled="removePending || !machine.removalAllowed || removeConfirmName !== machine.displayName" @click="removeMachine">{{ t(removePending ? 'remove.pending' : 'remove.confirm') }}</button>
              </div>
              <p v-if="removeError" class="removal-error" role="alert">{{ removeError }}</p>
            </section>
          </div>
        </template>

        <template v-else-if="page === 'maintenance' && machine">
          <header class="page-intro maintenance-intro"><h1>{{ t('machineMaint.title') }} <span>— {{ machineLabel(machine) }}</span></h1><p>{{ machine.os || t('machines.distributionPending') }} · {{ t('machineMaint.manager', { manager: supportsDebianAPT(machine) ? 'APT' : '—' }) }}</p></header>
          <div class="maintenance-status-head">
            <SectionHeading :title="t('machineMaint.status')" />
            <div class="glass maintenance-counts"><div><strong>{{ maintenanceInventory?.updates ?? '—' }}</strong><span>{{ maintenanceInventory?.updates === 1 ? t('machineMaint.updatesOne') : t('machineMaint.updates') }}</span></div><div><strong>{{ maintenanceInventory?.securityUpdates ?? '—' }}</strong><span>{{ t('machineMaint.security') }}</span></div><div><strong>{{ maintenanceNewInstalls ?? '—' }}</strong><span>{{ t('machineMaint.newInstall') }}</span></div><div><strong>{{ cleanupCount ?? '—' }}</strong><span>{{ t('machineMaint.cleanupSuggested') }}</span></div></div>
            <p class="detail-caption">{{ t('machineMaint.lastRead', { date: maintenanceCheckedAt }) }} <span>·</span>
              <strong class="maintenance-status" :class="'maintenance-status--' + maintenanceStatusTone(maintenanceReboot)" role="status"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ t(maintenanceReboot) }}</strong>
            </p>
            <p v-if="machine.installedKernel || postInstallReports.system" class="detail-caption">
              {{ t('detail.runningKernel') }} : {{ machine.kernel }}
              <span>·</span>
              {{ t('detail.installedKernel') }} : <strong class="maintenance-kernel-value" :class="{ 'maintenance-kernel-highlight': !postInstallReports.system && kernelRestartRecommended(machine) }">{{ postInstallReports.system ? '—' : machine.installedKernel }}</strong>
            </p>
            <p v-if="postInstallReports.inventory" class="detail-caption simulation-warning" role="status">
              {{ t('machineMaint.progress.inventoryPending') }}
            </p>
            <p v-if="cacheMessage === 'machineMaint.cacheAfterRefreshPendingRead'" class="detail-caption simulation-warning" role="status">
              {{ t(cacheMessage) }}
            </p>
            <p v-if="!supportsDebianAPT(machine)" class="detail-caption" role="status">{{ t('machineMaint.notSupported') }}</p>
            <p v-else-if="maintenanceLoading && !maintenanceState" class="detail-caption" role="status">{{ t('machineMaint.loading') }}</p>
            <p v-else-if="maintenanceReadError && !(rebootReconnect && isTemporaryManagerError(maintenanceReadError))" class="detail-caption" role="alert">{{ t('machineMaint.loadFailed') }}</p>
            <p v-else-if="maintenanceState?.status === 'not_collected'" class="detail-caption" role="status">{{ t('machineMaint.notCollected') }}</p>
            <p v-else-if="maintenanceState?.status === 'error'" class="detail-caption" role="alert">{{ t('machineMaint.collectionFailed', { reason: t('machineMaint.error.' + maintenanceState.errorCode) }) }}</p>
          </div>
          <div class="maintenance-detail-scroll">
            <div v-if="fleetInterruptiveBlock" class="fleet-maintenance-notice" role="status" aria-live="polite">
              <strong>{{ t('maintenanceGuard.title') }}</strong>
              <p>{{ t(fleetInterruptiveBlock) }}</p>
            </div>
            <div class="glass refresh-panel">
              <div><h2>{{ t('machineMaint.refreshRepos') }}</h2><p>{{ t('machineMaint.refreshDescription') }}</p></div>
              <button class="primary-button" type="button"
                :disabled="Boolean(fleetRefreshBlock) || cleanupBusy || !supportsDebianAPT(machine) || !machine.connected || machine.stopRequestedAt || machine.stopAcknowledgedAt || aptRefreshState?.capable !== true || aptRefreshLoading || aptRefreshReadError || aptRefreshSending || !aptRefreshState || aptRefreshState.status === 'pending' || aptInstallState?.status === 'pending' || rebootTracking || rebootSending"
                @click="requestAPTRefresh">{{ t(aptRefreshSending ? 'machineMaint.refresh.sending' : aptRefreshState?.status === 'failed' || aptRefreshState?.status === 'unknown' ? 'machineMaint.refresh.retry' : 'machineMaint.refresh.start') }}</button>
              <p v-if="supportsDebianAPT(machine) && aptRefreshState && !aptRefreshState.capable" class="detail-caption" role="status">{{ t('machineMaint.refresh.incompatible') }}</p>
              <p v-if="aptRefreshReadError && !(rebootReconnect && isTemporaryManagerError(aptRefreshReadError))" class="detail-caption maintenance-status maintenance-status--error" role="alert"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ t('machineMaint.refresh.readFailed') }}</p>
              <p v-if="aptRefreshActionError" class="detail-caption maintenance-status maintenance-status--warning" role="alert"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ t('machineMaint.refresh.unconfirmed') }}</p>
              <div class="refresh-details">
                <div>
                  <small>{{ t('machineMaint.lastResult') }}</small>
                  <strong class="maintenance-status" :class="'maintenance-status--' + maintenanceStatusTone(aptRefreshReadError ? null : aptRefreshState?.status)" role="status"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ aptRefreshState ? t('machineMaint.refresh.status.' + aptRefreshState.status) : '—' }}</strong>
                  <MaintenanceProgress
                    v-if="aptRefreshState?.status === 'pending' && !aptRefreshReadError"
                    :requested-at="aptRefreshState.requestedAt" />
                </div>
                <div><small>{{ t('machineMaint.lastReturn') }}</small><strong>{{ formatAPTRefreshTime(aptRefreshState?.finishedAt) }}</strong></div>
                <div><small>{{ t('machineMaint.schedule') }}</small><strong>{{ aptRefreshState?.capable === true && !aptRefreshReadError ? refreshPolicyLabel : '—' }}</strong></div>
                <div><small>{{ t('machineMaint.nextDue') }}</small><strong>{{ aptRefreshState?.capable === true && !aptRefreshReadError ? maintenanceScheduleLabel(refreshSchedule) : '—' }}</strong></div>
              </div>
              <div v-if="supportsDebianAPT(machine)" class="refresh-details cache-schedule">
                <div><small>{{ t('machineMaint.cacheFrequency') }}</small><strong>{{ maintenanceFrequency(maintenancePolicy?.read_every_hours) }}</strong></div>
                <div><small>{{ t('machineMaint.nextReadEstimated') }}</small><strong>{{ maintenanceScheduleLabel(readSchedule, true) }}</strong></div>
                <p class="schedule-note">{{ t('machineMaint.scheduleNote') }}</p>
              </div>
            </div>
            <SectionHeading :title="t('machineMaint.operations')" />
            <div class="tabs"><button :class="{ active: maintenanceTab === 'upgrade' }" @click="maintenanceTab = 'upgrade'">{{ t('machineMaint.upgrade') }}</button><button :class="{ active: maintenanceTab === 'cleanup' }" @click="maintenanceTab = 'cleanup'">{{ t('machineMaint.optionalCleanup') }}</button></div>
            <div class="glass operation-panel" v-if="maintenanceTab === 'upgrade'">
              <section class="apt-simulation-panel" :aria-label="aptPlanTitle">
                <h2>{{ aptPlanTitle }}</h2>
                <p>{{ aptPlanMessage }}</p>
                <p v-if="!supportsDebianAPT(machine)" class="simulation-note" role="status">{{ t('machineMaint.simulation.debianOnly') }}</p>
                <p v-else-if="!maintenanceSimulation" class="simulation-note" role="status">{{ t('machineMaint.simulation.notCollected') }}</p>
                <template v-else>
                  <p v-if="maintenanceSimulation.status === 'error'" class="simulation-note simulation-warning" role="alert">{{ t('machineMaint.simulation.failed', { reason: t('machineMaint.simulation.error.' + maintenanceSimulation.errorCode) }) }}</p>
                  <template v-if="maintenanceSimulationPlan">
                    <p class="simulation-note">{{ t('machineMaint.simulation.checkedAt', { date: maintenanceSimulationCheckedAt }) }}</p>
                    <p v-if="maintenanceSimulation.status === 'error' || maintenanceState?.status !== 'ok' || !maintenanceSimulationMatchesInventory || !machine.connected || maintenanceReadError || postInstallReports.inventory || aptPlanView.historical" class="simulation-note simulation-warning" role="status">{{ t('machineMaint.simulation.historical') }}</p>
                    <p v-if="upgradeTable.countDifference" class="simulation-note">{{ t('machineMaint.simulation.countDifference', upgradeTable.countDifference) }}</p>
                    <p v-if="maintenanceSimulationPlan.notUpgraded > 0" class="simulation-note">{{ t('machineMaint.simulation.keptCount', { count: maintenanceSimulationPlan.notUpgraded }) }}</p>
                    <p v-if="maintenanceSimulationPlan.removals.length" class="simulation-note simulation-warning">{{ t('machineMaint.simulation.removalCount', { count: maintenanceSimulationPlan.removals.length }) }} {{ t('machineMaint.simulation.removalsWarning') }}</p>
                  </template>
                  <p v-else-if="maintenanceSimulation.status === 'error'" class="simulation-note">{{ t('machineMaint.simulation.noPlan') }}</p>
                </template>
                <div class="apt-install-action">
                  <button type="button" class="primary-button" :disabled="!aptInstallReady" @click="requestAPTInstall">
                    {{ t(aptInstallSending ? 'machineMaint.install.sending' : 'machineMaint.install.button') }}
                  </button>
                  <p v-if="aptInstallState" class="simulation-note maintenance-status" :class="'maintenance-status--' + maintenanceStatusTone(aptInstallReadError ? null : aptInstallState.status)" role="status">
                    <span class="maintenance-status-icon" aria-hidden="true"></span>
                    {{ t('machineMaint.install.statusLabel') }} : {{ t('machineMaint.install.status.' + aptInstallState.status) }}
                    <span v-if="aptInstallState.finishedAt > 0"> · {{ formatAPTRefreshTime(aptInstallState.finishedAt) }}</span>
                  </p>
                  <MaintenanceProgress
                    v-if="aptInstallState?.status === 'pending' && !aptInstallReadError"
                    :requested-at="aptInstallState.requestedAt" />
                  <p v-if="supportsDebianAPT(machine) && aptInstallState && !aptInstallState.capable" class="simulation-note">{{ t('machineMaint.install.helperMissing') }}</p>
                  <p v-if="maintenanceSimulationPlan?.removals.length" class="simulation-note simulation-warning">{{ t('machineMaint.install.removalsBlocked') }}</p>
                  <p v-if="aptInstallActionError || (aptInstallReadError && !(rebootReconnect && isTemporaryManagerError(aptInstallReadError)))" class="simulation-note maintenance-status maintenance-status--warning" role="alert"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ t('machineMaint.install.failedRequest') }}</p>
                  <div class="reboot-action" v-if="aptInstallState?.status === 'success'">
                    <button v-if="!rebootDone && rebootJustified" class="primary-button" type="button" :disabled="!rebootReady" @click="requestReboot">
                      {{ t(rebootSending ? 'machineMaint.reboot.sending' : 'machineMaint.reboot.button') }}
                    </button>
                    <p v-if="rebootEligible && !rebootActionError" class="simulation-note">{{ t('machineMaint.reboot.explanation') }}</p>
                    <p v-if="rebootAttempt && !rebootOverdue" class="simulation-note" role="status">{{ t('machineMaint.reboot.verifying') }}</p>
                    <p v-if="rebootState && !rebootAttempt && rebootDisplayStatus !== 'not_requested' && (!rebootReadError || rebootTracking)" class="simulation-note maintenance-status" :class="'maintenance-status--' + maintenanceStatusTone(rebootReadError ? null : rebootDisplayStatus)" role="status"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ t(rebootWaiting ? 'machineMaint.reboot.waiting' : 'machineMaint.reboot.status.' + rebootDisplayStatus) }}</p>
                    <MaintenanceProgress
                      v-if="rebootTracking && !rebootAttempt && !rebootOverdue"
                      :requested-at="rebootState.requestedAt" />
                    <p v-if="rebootWarning" class="simulation-note maintenance-status maintenance-status--warning" role="alert"><span class="maintenance-status-icon" aria-hidden="true"></span>{{ t(rebootOverdue ? 'machineMaint.reboot.delayed' : rebootActionError || 'machineMaint.reboot.error') }}</p>
                  </div>
                </div>
                <template v-if="supportsDebianAPT(machine) && maintenanceSimulation && maintenanceSimulationPlan">
                  <p v-if="upgradeTable.merged" class="simulation-note">{{ t(cacheMessage) }}</p>
                  <div v-if="upgradeTable.rows.length" class="table-wrap"><table><thead><tr><th>{{ t('machineMaint.package') }}</th><th>{{ t('machineMaint.simulation.action') }}</th><th>{{ t('machineMaint.currentVersion') }}</th><th>{{ t('machineMaint.targetVersion') }}</th><th v-if="upgradeTable.merged">{{ t('machineMaint.security') }}</th></tr></thead>
                    <tbody>
                      <tr v-for="op in upgradeTable.rows" :key="op.name" :class="{ 'simulation-removal': op.action === 'remove' || op.action === 'purge' }"><td>{{ op.name }}</td><td>{{ t('machineMaint.simulation.action.' + op.action) }}</td><td>{{ op.currentVersion ?? '—' }}</td><td>{{ op.targetVersion ?? '—' }}</td><td v-if="upgradeTable.merged">{{ op.action !== 'upgrade' ? '—' : t(op.security === true ? 'machineMaint.fromSecurityRepo' : op.security === false ? 'machineMaint.otherRepo' : 'machineMaint.securityUndetermined') }}</td></tr>
                    </tbody></table></div>
                  <p v-else class="simulation-note" role="status">{{ t('machineMaint.simulation.noOperations') }}</p>
                </template>
              </section>
              <details v-if="!upgradeTable.merged" class="apt-candidates-details" :open="!maintenanceSimulationPlan || !!upgradeTable.countDifference">
                <summary>{{ t('machineMaint.aptCandidates') }}</summary>
                <p>{{ t(cacheMessage) }}</p>
                <p v-if="maintenanceSimulationPlan" class="simulation-note">{{ t('machineMaint.simulation.separateCandidates') }}</p>
                <div v-if="maintenanceInventory?.packages?.length" class="table-wrap"><table><thead><tr><th>{{ t('machineMaint.package') }}</th><th>{{ t('machineMaint.currentVersion') }}</th><th>{{ t('machineMaint.targetVersion') }}</th><th>{{ t('machineMaint.security') }}</th></tr></thead>
                  <tbody>
                    <tr v-for="pkg in maintenanceInventory.packages" :key="pkg.name"><td>{{ pkg.name }}</td><td>{{ pkg.installedVersion }}</td><td>{{ pkg.availableVersion }}</td><td>{{ t(pkg.security === true ? 'machineMaint.fromSecurityRepo' : pkg.security === false ? 'machineMaint.otherRepo' : 'machineMaint.securityUndetermined') }}</td></tr>
                  </tbody></table></div>
                <p v-else class="simulation-note" role="status">{{ maintenanceInventory?.updates === 0 ? t('machineMaint.noCandidates') : t('machineMaint.noData') }}</p>
              </details>
            </div>
            <div class="glass operation-panel" v-else>
              <h2>{{ t('machineMaint.optionalCleanup') }}</h2>
              <p>{{ t('machineMaint.cleanup.readOnly') }}</p>
              <p v-if="!supportsDebianAPT(machine)" class="simulation-note">{{ t('machineMaint.cleanup.debianOnly') }}</p>
              <p v-else-if="cleanupObservation?.status === 'error'" class="simulation-note simulation-warning" role="alert">{{ t('machineMaint.cleanup.failedSimulation') }}</p>
              <p v-else-if="!cleanupPlan" class="simulation-note">{{ t('machineMaint.cleanup.unavailable') }}</p>
              <template v-else>
                <p class="simulation-note">{{ t('machineMaint.simulation.checkedAt', { date: cleanupCheckedAt }) }}</p>
                <p v-if="cleanupCount === null" class="simulation-note simulation-warning">{{ t('machineMaint.simulation.historical') }}</p>
                <div v-if="cleanupPlan.operations.length" class="table-wrap"><table><thead><tr><th>{{ t('machineMaint.package') }}</th><th>{{ t('machineMaint.currentVersion') }}</th></tr></thead><tbody>
                  <tr v-for="op in cleanupPlan.operations" :key="op.name"><td>{{ op.name }}</td><td>{{ op.currentVersion }}</td></tr>
                </tbody></table></div>
                <p v-else class="simulation-note" role="status">{{ t('machineMaint.cleanup.empty') }}</p>
              </template>
              <div v-if="supportsDebianAPT(machine)" class="apt-install-action">
                <button class="primary-button" type="button" :disabled="!cleanupEligible" @click="requestCleanup">{{ t(cleanupSending ? 'machineMaint.install.sending' : 'machineMaint.cleanup.button') }}</button>
                <p v-if="cleanupState" class="simulation-note" role="status">{{ t('machineMaint.cleanup.statusLabel') }} : {{ t(cleanupState.status === 'sent' ? 'machineMaint.cleanup.sent' : cleanupState.status === 'not_requested' ? 'machineMaint.cleanup.notRequested' : 'machineMaint.install.status.' + cleanupState.status) }}</p>
                <MaintenanceProgress v-if="['pending','sent'].includes(cleanupState?.status) && !cleanupReadError" :requested-at="cleanupState.requestedAt" />
                <p v-if="!cleanupState?.capable && !cleanupBusy" class="simulation-note">{{ t('machineMaint.cleanup.incompatible') }}</p>
                <p v-if="cleanupReadError || cleanupActionError" class="simulation-note simulation-warning" role="alert">{{ t('machineMaint.install.failedRequest') }}</p>
              </div>
            </div>
          </div>

          <dialog ref="cleanupDialog" class="glass removal-dialog maintenance-confirm-dialog"
                  aria-labelledby="cleanup-dialog-title" @cancel.prevent="resetCleanupConfirmation">
            <template v-if="cleanupConfirmation">
              <h2 id="cleanup-dialog-title">{{ t('machineMaint.cleanup.confirmTitle') }}</h2>
              <p><strong>{{ cleanupConfirmation.name }}</strong></p>
              <p>{{ t('machineMaint.cleanup.confirm', { count: cleanupConfirmation.count }) }}</p>
              <div v-if="cleanupConfirmation.managerHost" class="manager-host-warning"><ManagerHostMark /><p>{{ t('machineMaint.cleanup.hostWarning') }}</p></div>
              <p class="simulation-warning maintenance-confirm-warning" :class="{ 'maintenance-confirm-warning--hidden': cleanupConfirmReady }" :aria-hidden="cleanupConfirmReady" role="status">{{ t(fleetInterruptiveBlock || 'machineMaint.install.confirmUnavailable') }}</p>
              <div class="maintenance-confirm-actions">
                <button class="removal-action" type="button" autofocus @click="resetCleanupConfirmation">{{ t('common.cancel') }}</button>
                <button class="primary-button" type="button" :disabled="!cleanupConfirmReady" @click="confirmCleanup">{{ t('machineMaint.cleanup.confirmButton') }}</button>
              </div>
            </template>
          </dialog>

          <dialog ref="aptInstallDialog"
                  class="glass removal-dialog maintenance-confirm-dialog"
                  aria-labelledby="apt-install-dialog-title"
                  :aria-describedby="aptInstallConfirmation?.managerHost ? 'apt-install-dialog-description apt-install-host-warning' : 'apt-install-dialog-description'"
                  @cancel.prevent="resetAPTInstallConfirmation">
            <template v-if="aptInstallConfirmation">
              <h2 id="apt-install-dialog-title">{{ t('machineMaint.install.confirmTitle') }}</h2>

              <p><strong>{{ aptInstallConfirmation.name }}</strong></p>

              <div class="simulation-counts maintenance-confirm-counts">
                <div>
                  <strong>{{ aptInstallConfirmation.upgrades }}</strong>
                  <span>{{ t('machineMaint.simulation.upgrades') }}</span>
                </div>
                <div>
                  <strong>{{ aptInstallConfirmation.installs }}</strong>
                  <span>{{ t('machineMaint.simulation.installs') }}</span>
                </div>
              </div>

              <p id="apt-install-dialog-description">
                {{ t('machineMaint.install.confirm', {
                  name: aptInstallConfirmation.name,
                  count: aptInstallConfirmation.upgrades + aptInstallConfirmation.installs
                }) }}
              </p>

              <div v-if="aptInstallConfirmation.managerHost" class="manager-host-warning">
                <ManagerHostMark />
                <p id="apt-install-host-warning">{{ t('machineMaint.install.hostWarning') }}</p>
              </div>

              <p class="simulation-warning maintenance-confirm-warning"
                 :class="{ 'maintenance-confirm-warning--hidden': aptInstallConfirmEligible }"
                 :aria-hidden="aptInstallConfirmEligible"
                 role="status">
                {{ t(fleetInterruptiveBlock || 'machineMaint.install.confirmUnavailable') }}
              </p>

              <div class="maintenance-confirm-actions">
                <button class="removal-action" type="button" autofocus
                        @click="resetAPTInstallConfirmation">
                  {{ t('common.cancel') }}
                </button>
                <button class="primary-button" type="button"
                        :disabled="!aptInstallConfirmReady"
                        :class="{ 'maintenance-confirm-checking': aptInstallConfirmEligible && !aptInstallConfirmReady }"
                        :aria-busy="aptInstallConfirmEligible && !aptInstallConfirmReady"
                        @click="confirmAPTInstall">
                  {{ t(aptInstallConfirmation.managerHost ? 'machineMaint.install.hostConfirmButton' : 'machineMaint.install.confirmButton') }}
                </button>
              </div>
            </template>
          </dialog>

          <dialog ref="rebootDialog"
                  class="glass removal-dialog maintenance-confirm-dialog"
                  aria-labelledby="reboot-dialog-title"
                  :aria-describedby="rebootConfirmation?.managerHost ? 'reboot-dialog-description reboot-host-warning' : 'reboot-dialog-description'"
                  @cancel.prevent="resetRebootConfirmation">
            <template v-if="rebootConfirmation">
              <h2 id="reboot-dialog-title">
                {{ t('machineMaint.reboot.confirmTitle') }}
              </h2>

              <p><strong>{{ rebootConfirmation.name }}</strong></p>

              <p id="reboot-dialog-description" class="simulation-warning">
                {{ t('machineMaint.reboot.confirm', {
                  name: rebootConfirmation.name
                }) }}
              </p>

              <div v-if="rebootConfirmation.managerHost" class="manager-host-warning">
                <ManagerHostMark />
                <p id="reboot-host-warning">{{ t('machineMaint.reboot.hostWarning') }}</p>
              </div>

              <p class="simulation-warning maintenance-confirm-warning"
                 :class="{ 'maintenance-confirm-warning--hidden': rebootConfirmEligible }"
                 :aria-hidden="rebootConfirmEligible"
                 role="status">
                {{ t(fleetInterruptiveBlock || 'machineMaint.reboot.confirmUnavailable') }}
              </p>

              <div class="maintenance-confirm-actions">
                <button class="removal-action" type="button" autofocus
                        @click="resetRebootConfirmation">
                  {{ t('common.cancel') }}
                </button>
                <button class="primary-button" type="button"
                        :disabled="!rebootConfirmReady"
                        :class="{ 'maintenance-confirm-checking': rebootConfirmEligible && !rebootConfirmReady }"
                        :aria-busy="rebootConfirmEligible && !rebootConfirmReady"
                        @click="confirmReboot">
                  {{ t(rebootConfirmation.managerHost ? 'machineMaint.reboot.hostConfirmButton' : 'machineMaint.reboot.confirmButton') }}
                </button>
              </div>
            </template>
          </dialog>
        </template>

        <template v-else-if="page === 'backups'"><BackupsPage
            :csrf-token="session.csrfToken"
            @unauthorized="authenticationLost"
            @restore="startRestore"
          /></template>

        <template v-else-if="page === 'settings'"><SettingsPage
            :csrf-token="session.csrfToken"
            :machines="machines"
            :inventory-ready="inventoryKnown && !inventoryError"
            @unauthorized="authenticationLost"
          /></template>

        <AgentUpgrade
          v-if="upgradeMachine"
          :key="upgradeMachine.id"
          :machine="upgradeMachine"
          :csrf-token="session.csrfToken"
          :refresh-tick="inventoryNow"
          :inventory-error="Boolean(inventoryError) ||
            !machines.some(item => item.id === upgradeMachine.id)"
          :inline-target="upgradeInlineTarget"
          :fleet-block-reason="fleetBlock(upgradeMachine, 'interruptive')"
          @guard-refused="handleFleetRefusal"
          @maintenance-requested="refreshInventory(false)"
          @dialog-context="setUpgradeContext"
          @unauthorized="authenticationLost"
        />
      </div>
    </main>
  </div>
</template>

<style scoped>
.fleet-maintenance-notice{
  margin:0 0 16px;padding:13px 18px;border:1px solid #ca996e;border-left:4px solid #efb17e;border-radius:12px;
  background:linear-gradient(120deg,#5a483f66,#293d45e6);color:#f5d0ae;
}
.fleet-maintenance-notice strong{display:block;color:#f2bc90;font-size:15px}
.fleet-maintenance-notice p{margin:5px 0 0;line-height:1.45;font-size:14px}
.agent-upgrade-slot{display:contents}
.manager-host-warning{
  margin:16px 0;
  padding:13px 15px;
  border:1px solid #b68b65;
  border-radius:10px;
  background:#674b343b;
}
.removal-dialog .manager-host-warning p{
  margin:7px 0 0;
  color:#ffdab8;
  font-size:13px;
  line-height:1.55;
}
.refresh-details.cache-schedule{grid-template-columns:repeat(2,minmax(0,1fr))}
.refresh-details .schedule-note{grid-column:1/-1;font-size:12px;margin:12px 0 0}
@media(max-width:650px){
  .refresh-details.cache-schedule{grid-template-columns:1fr}
}
.inventory-feedback{display:flex;justify-content:space-between;align-items:center;gap:16px;padding:20px 24px;margin:16px 0;border:1px solid #a77b65;border-radius:12px;background:#3d3530;color:#ffdbc1;font-size:14px;line-height:1.5}
.inventory-feedback button{border:1px solid #e8b185;border-radius:8px;background:#503f36;color:#ffe3ca;padding:9px 17px;font-weight:800}
@media(max-width:570px){.inventory-feedback{flex-wrap:wrap}}
.auth-state{min-height:100vh;min-height:100dvh;display:flex;flex-direction:column;justify-content:center;align-items:center;gap:18px;text-align:center;padding:35px 24px;background:radial-gradient(ellipse at 50% 30%,#35444b,transparent 60%),#172127;color:#e9ece9}
.auth-state-mark{display:grid;place-items:center;width:65px;height:65px;border:1px solid #bc8a62;border-radius:14px;background:#26373e;color:#ebb17f;font-size:40px;font-weight:800}
.auth-state h1{font-family:Georgia,"Times New Roman",serif;font-size:clamp(34px,5vw,51px)}
.auth-state p{max-width:460px;color:#c5d1d1;font-size:16px;line-height:1.65}
.auth-state button{margin-top:10px;border:1px solid #e4b183;border-radius:10px;background:linear-gradient(#edb580,#d28d55);color:#15242b;padding:12px 25px;font-weight:800}
.system-card-placement{position:relative;display:flex;min-width:0}
.system-card-placement .system-card{flex:1;min-width:0}
.system-reported-at{font-size:12px;opacity:.8}
.agent-remove-button{position:absolute;left:50%;bottom:calc(100% + 16px);transform:translateX(-50%);z-index:1;padding:11px 24px;border:1px solid #d49e80;border-radius:11px;background:linear-gradient(180deg,#a47158,#795044);color:#fff1e4;font-size:14px;font-weight:800;white-space:nowrap;box-shadow:0 6px 13px #0b131977,inset 0 1px 0 #f7d3b533;cursor:pointer}
.agent-remove-button:hover{filter:brightness(1.12)}
@media(max-width:900px){.system-card-placement{flex-direction:column}.agent-remove-button{position:static;align-self:flex-end;transform:none;margin-bottom:14px}}
.removal-overlay{position:fixed;inset:0;z-index:50;display:grid;place-items:center;padding:18px;background:#071116d9}
:deep(.agent-upgrade-dialog),.removal-dialog{width:min(640px,100%);max-height:calc(100dvh - 36px);overflow-y:auto;padding:24px 28px;border-color:#9e7665;background:linear-gradient(135deg,#344149,#283339)}
.removal-dialog-header{display:flex;justify-content:space-between;gap:18px;align-items:start}
:deep(.agent-upgrade-dialog h2),.removal-dialog h2{font-size:23px;color:#f0c1a5;margin:0 0 10px}
:deep(.agent-upgrade-dialog p),.removal-dialog p{font-size:14px;line-height:1.6;color:#e0ddd7;margin:8px 0 12px}
.removal-dialog label{display:block;margin-top:17px;font-size:13px;font-weight:750;color:#fff1e8}
.removal-dialog input{display:block;width:100%;padding:11px 13px;margin:8px 0;border:1px solid #8c7a6b;border-radius:8px;background:#202d33;color:#fff;font:inherit}
.removal-dialog input:focus-visible{outline:2px solid #ecc29e;outline-offset:2px}
.removal-dialog small{display:block;font-size:12px;line-height:1.5;color:#cbd2cf}
.removal-close{border:1px solid #8c7770;border-radius:8px;background:#29363d;color:#f5e3d9;font-size:23px;line-height:1;padding:5px 10px;cursor:pointer}
.removal-step{margin-top:20px;padding-top:16px;border-top:1px solid #63727a}
.removal-step h3{font-size:16px;color:#f5c9a6;margin:0 0 8px}
.removal-dialog .removal-info{color:#f4dfc8}
.removal-status-content{display:flex;align-items:flex-start;gap:12px;padding:12px;border:1px solid #8c7770;border-radius:8px;color:#f4dfc8}
.removal-status-icon{width:24px;height:24px;flex:0 0 24px}
.removal-status-text{min-width:0}
.removal-status-text strong{display:block;font-size:14px;line-height:1.5}
.removal-dialog .removal-status-text p{margin:4px 0 0;color:#e2e5e3}
.removal-status-content.removal-status-ready{color:#a7e7bd;border-color:#629a77}
.removal-dialog .removal-success{color:#a7e7bd}
.removal-dialog .removal-error{color:#ffb6a7;font-weight:700}
:deep(.agent-upgrade-dialog .removal-action),.removal-action,.removal-button{padding:10px 17px;margin-top:8px;border:1px solid #e7ae91;border-radius:8px;background:#9e5344;color:#fff5ed;font-weight:800;cursor:pointer}
:deep(.agent-upgrade-dialog .removal-action),.removal-action{background:#45616a;border-color:#86a8ab}
:deep(.agent-upgrade-dialog .removal-action:disabled),.removal-action:disabled,.removal-button:disabled{cursor:not-allowed;opacity:.45}
.removal-command{white-space:pre-wrap;overflow-wrap:anywhere;padding:13px 15px;border:1px solid #667880;border-radius:8px;background:#15252c;color:#f4efe8;font-size:13px;line-height:1.65}
@media(max-width:570px){:deep(.agent-upgrade-dialog),.removal-dialog{padding:21px 17px}}
:deep(.agent-upgrade-dialog),.maintenance-confirm-dialog{margin:auto;width:min(640px,calc(100% - 36px));color:#e0ddd7}
:deep(.agent-upgrade-dialog::backdrop),.maintenance-confirm-dialog::backdrop{background:#071116d9}
:deep(.agent-upgrade-dialog .maintenance-confirm-counts),.simulation-counts.maintenance-confirm-counts{grid-template-columns:repeat(2,minmax(0,1fr));margin-bottom:16px}
:deep(.agent-upgrade-dialog .maintenance-confirm-actions),.maintenance-confirm-actions{display:flex;justify-content:flex-end;align-items:center;gap:12px;flex-wrap:wrap;margin-top:22px}
:deep(.agent-upgrade-dialog .maintenance-confirm-actions button),.maintenance-confirm-actions button{margin:0;font-size:15px;padding:11px 20px}
.maintenance-confirm-warning--hidden{visibility:hidden}
.maintenance-confirm-actions .primary-button.maintenance-confirm-checking:disabled{
  transition:opacity .15s ease .35s;
  cursor:progress;
}
@media(prefers-reduced-motion:reduce){
  .maintenance-confirm-actions .primary-button.maintenance-confirm-checking:disabled{
    transition:none;
  }
}
.apt-simulation-panel{padding-bottom:19px}
.simulation-note{margin:9px 0 12px;line-height:1.55}
:deep(.agent-upgrade-dialog .simulation-warning),.simulation-warning{color:#f1ba9c!important}
:deep(.agent-upgrade-dialog .simulation-counts),.simulation-counts{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:10px;margin-top:18px}
:deep(.agent-upgrade-dialog .simulation-counts>div),.simulation-counts>div{display:flex;flex-direction:column;gap:6px;padding:13px;border:1px solid #586a70;border-radius:9px;background:#243239}
:deep(.agent-upgrade-dialog .simulation-counts strong),.simulation-counts strong{font-size:27px;color:#f0b488}
:deep(.agent-upgrade-dialog .simulation-counts span),.simulation-counts span{font-size:12px;color:#d0d9d8}
.operation-panel .simulation-removal td:first-child{color:#f0b48c;font-weight:800}
.apt-candidates-details{margin-top:18px;padding-top:16px;border-top:1px solid #66777b}
.apt-candidates-details summary{cursor:pointer;font-size:18px;font-weight:750;color:#e9ba90}
@media(max-width:570px){.simulation-counts{grid-template-columns:repeat(2,minmax(0,1fr))}.simulation-counts strong{font-size:23px}}

/* M6 : présentation uniquement. Aucun état de maintenance n'est modifié. */
.apt-install-action{margin-top:20px}
.detail-caption .maintenance-status--neutral{font-weight:inherit}
.maintenance-status--success{color:#a7e7bd;font-weight:700}
.maintenance-status--warning{color:#ffb574;font-weight:750}
.maintenance-status--error{color:#ffb6a7;font-weight:750}
.maintenance-status .maintenance-status-icon{display:inline-block;margin:0 .45em 0 0;line-height:1;font-weight:800}
.maintenance-status--neutral .maintenance-status-icon{display:none}
.maintenance-status--success .maintenance-status-icon::before{content:'✓'}
.maintenance-status--warning .maintenance-status-icon::before{content:'⚠'}
.maintenance-status--error .maintenance-status-icon::before{content:'✕'}
.maintenance-kernel-value{font-weight:inherit}
.maintenance-kernel-highlight{color:#ffb574;font-weight:750}
/* Les erreurs de communication ne prouvent pas l'échec de l'opération. */
.maintenance-detail-view .maintenance-status--success{color:#a7e7bd;font-weight:700}
.maintenance-detail-view .maintenance-status--warning{color:#ffb574;font-weight:750}
.maintenance-detail-view .maintenance-status--error{color:#ffb6a7;font-weight:750}

/* G1.4 - Finition des commandes. */
.auth-state button{background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
.inventory-feedback button,.removal-close,:deep(.agent-upgrade-dialog .removal-action),.removal-action{background:var(--hma-secondary-face);border-color:var(--hma-secondary-edge);color:var(--hma-secondary-text);box-shadow:var(--hma-secondary-shadow)}
.agent-remove-button,.removal-button{background:var(--hma-danger-face);border-color:var(--hma-danger-edge);color:var(--hma-danger-text);box-shadow:var(--hma-danger-shadow)}
.auth-state button:hover:not(:disabled),.inventory-feedback button:hover:not(:disabled),.removal-close:hover:not(:disabled),.removal-button:hover:not(:disabled),.removal-action:hover:not(:disabled),:deep(.agent-upgrade-dialog .removal-action:hover:not(:disabled)){filter:brightness(1.09)}
</style>
