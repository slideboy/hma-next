<script setup>
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { t } from './i18n.js'
import { maintenanceGuardError } from './maintenanceGuard.js'
import { machineLabel, agentUpgradeTarget } from './machinePresentation.js'
import AgentUpgradeNotice from './AgentUpgradeNotice.vue'
import MaintenanceProgress from './MaintenanceProgress.vue'
import {
  adminMachineUpgrade,
  adminRequestAgentUpgrade,
  canRequestAgentUpgrade,
  ApiError,
} from './adminAuth.js'

const props = defineProps({
  machine: { type: Object, required: true },
  csrfToken: { type: String, required: true },
  refreshTick: { type: Number, required: true },
  inventoryError: { type: Boolean, default: false },
  inlineTarget: { type: Object, default: null },
  fleetBlockReason: { type: String, default: 'maintenanceGuard.unavailable' },
})

const emit = defineEmits(['unauthorized', 'dialog-context', 'guard-refused', 'maintenance-requested'])

const state = ref(null)
const sending = ref(false)
const readError = ref(false)
const actionError = ref(false)
const upgradeDialog = ref(null)
const confirmation = ref(null)
const following = ref(false)
const requestedAt = ref(0)
const outcome = ref(null)

let active = true
let refreshTask = null

const differentVersion = computed(() =>
  Boolean(agentUpgradeTarget(
    props.machine.agentVersion, state.value?.availableVersion)))

const ready = computed(() =>
  !sending.value &&
  !props.fleetBlockReason &&
  !props.inventoryError && !readError.value &&
  canRequestAgentUpgrade(props.machine, state.value))

const confirmEligible = computed(() =>
  !!confirmation.value &&
  !props.fleetBlockReason &&
  !props.inventoryError && !readError.value &&
  canRequestAgentUpgrade(props.machine, state.value) &&
  props.machine.id === confirmation.value.id &&
  props.machine.agentVersion === confirmation.value.current &&
  state.value.availableVersion === confirmation.value.version)

const confirmReady = computed(() =>
  ready.value && confirmEligible.value)

const followupStatus = computed(() => {
  if (sending.value) return 'sending'
  if (outcome.value === 'not_sent') return 'confirmUnavailable'
  if (outcome.value === 'uncertain') return 'actionError'

  if (state.value?.version !== confirmation.value?.version ||
      state.value?.status === 'not_requested') return 'unknown'

  return state.value?.status ?? 'unknown'
})

const followupBusy = computed(() =>
  ['sending', 'pending', 'accepted'].includes(followupStatus.value))

const followupCompleted = computed(() =>
  following.value && followupStatus.value === 'completed')

const showStatus = computed(() =>
  state.value && state.value.status !== 'not_requested' &&
  (state.value.status !== 'completed' ||
    (!differentVersion.value &&
      state.value.version === props.machine.agentVersion)))

function resetConfirmation() {
  if (sending.value) return
  if (upgradeDialog.value?.open) upgradeDialog.value.close()
  confirmation.value = null
  following.value = false
  requestedAt.value = 0
  outcome.value = null
  emit('dialog-context', null)
}

async function openConfirmation() {
  if (!ready.value || confirmation.value) return

  confirmation.value = {
    id: props.machine.id,
    name: machineLabel(props.machine),
    current: props.machine.agentVersion,
    version: state.value.availableVersion,
  }

  const target = confirmation.value
  emit('dialog-context', props.machine)
  await nextTick()

  if (!active || confirmation.value !== target) return

  if (!upgradeDialog.value?.isConnected) {
    resetConfirmation()
    return
  }

  upgradeDialog.value.showModal()
}

function refresh() {
  if (!active || sending.value) return
  if (refreshTask) return refreshTask

  refreshTask = readState().finally(() => {
    refreshTask = null
  })
  return refreshTask
}

async function readState() {
  try {
    const result = await adminMachineUpgrade(props.machine.id)
    if (!active) return
    state.value = result
    readError.value = false

    // A lost POST response is not proof of failure.
    // Recover tracking only from a matching observed operation.
    if (outcome.value === 'uncertain' &&
        result.version === confirmation.value?.version &&
        (['pending', 'accepted'].includes(result.status) ||
         (result.status === 'completed' &&
          props.machine.agentVersion === result.version))) {
      outcome.value = 'sent'
      actionError.value = false
    }
  } catch (error) {
    if (!active) return
    if (error instanceof ApiError && error.status === 401) {
      emit('unauthorized')
    } else {
      readError.value = true
    }
  }
}

async function requestUpgrade() {
  if (!upgradeDialog.value?.open || !confirmReady.value) return

  const target = confirmation.value
  following.value = true
  requestedAt.value = Math.floor(Date.now() / 1000)
  outcome.value = null
  sending.value = true
  actionError.value = false

  try {
    // Let an existing background read finish before confirming.
    // Recheck the selection and eligibility with the latest data.
    await refreshTask

    if (!active || !upgradeDialog.value?.open ||
        confirmation.value !== target || !confirmEligible.value) {
      outcome.value = 'not_sent'
      return
    }

    const version = target.version

    await adminRequestAgentUpgrade(
      props.machine.id, version, props.csrfToken)

    if (active) {
      emit('maintenance-requested')
      outcome.value = 'sent'
      state.value = {
        ...state.value,
        status: 'pending',
        version,
      }
    }
  } catch (error) {
    if (!active) return
    if (error instanceof ApiError && error.status === 401) {
      emit('unauthorized')
    } else if (maintenanceGuardError(error)) {
      // An explicit interlock refusal is not an uncertain operation.
      following.value = false
      emit('guard-refused', target.id, maintenanceGuardError(error))
    } else {
      outcome.value = 'uncertain'
      actionError.value = true
    }
  } finally {
    sending.value = false
  }

  if (active) await refresh()
}

watch(() => props.refreshTick, refresh, { immediate: true })

onBeforeUnmount(() => {
  active = false
  if (upgradeDialog.value?.open) upgradeDialog.value.close()
})
</script>

<template>
  <Teleport v-if="inlineTarget" :to="inlineTarget">
    <div class="agent-upgrade">
    <AgentUpgradeNotice
      v-if="differentVersion"
      :version="state.availableVersion"
    />

    <small v-if="differentVersion && !state.capable"
           class="upgrade-note">
      {{ t('agentUpgrade.manualRequired') }}
    </small>

    <button v-if="differentVersion && state.capable &&
                  !['pending', 'accepted'].includes(state.status)"
            type="button"
            :disabled="!ready"
            @click="openConfirmation">
      {{ t('agentUpgrade.action') }}
    </button>

    <small v-if="differentVersion && state.capable && fleetBlockReason"
           class="upgrade-note" role="status">
      {{ t(fleetBlockReason) }}
    </small>

    <small v-if="showStatus"
           role="status"
           :class="{
             'upgrade-success': state.status === 'completed',
             'upgrade-note': ['failed', 'expired', 'unknown']
               .includes(state.status)
           }">
      {{ t('agentUpgrade.' + state.status, {
        version: state.version
      }) }}
    </small>

    <small v-if="readError" class="upgrade-note" role="status">
      {{ t('agentUpgrade.readError') }}
    </small>

    <small v-if="actionError" class="upgrade-note" role="alert">
      {{ t('agentUpgrade.actionError') }}
    </small>

    </div>
  </Teleport>

    <dialog ref="upgradeDialog"
            class="glass removal-dialog maintenance-confirm-dialog agent-upgrade-dialog"
            aria-labelledby="agent-upgrade-dialog-title"
            aria-describedby="agent-upgrade-dialog-description"
            @cancel.prevent="resetConfirmation">
      <template v-if="confirmation">
        <h2 id="agent-upgrade-dialog-title">
          {{ t('agentUpgrade.confirmTitle') }}
        </h2>

        <p><strong>{{ confirmation.name }}</strong></p>

        <div class="simulation-counts maintenance-confirm-counts">
          <div>
            <strong>{{ confirmation.current }}</strong>
            <span>{{ t(followupCompleted
              ? 'agentUpgrade.previousVersion'
              : 'agentUpgrade.installedVersion') }}</span>
          </div>
          <div>
            <strong>{{ confirmation.version }}</strong>
            <span>{{ t(followupCompleted
              ? 'agentUpgrade.installedVersion'
              : 'agentUpgrade.targetVersion') }}</span>
          </div>
        </div>

        <template v-if="!following">
        <div id="agent-upgrade-dialog-description">
          <p>{{ t('agentUpgrade.confirmDescription') }}</p>
          <p>{{ t('agentUpgrade.confirmBackup') }}</p>
        </div>

        <p v-if="!confirmEligible"
           class="simulation-warning"
           role="status">
          {{ t(fleetBlockReason || 'agentUpgrade.confirmUnavailable') }}
        </p>

        <div class="maintenance-confirm-actions">
          <button class="removal-action"
                  type="button"
                  autofocus
                  @click="resetConfirmation">
            {{ t('common.cancel') }}
          </button>

          <button class="primary-button"
                  type="button"
                  :disabled="!confirmReady"
                  @click="requestUpgrade">
            {{ t('agentUpgrade.action') }}
          </button>
        </div>
        </template>

        <template v-else>
          <div id="agent-upgrade-dialog-description"
               class="upgrade-followup"
               role="status"
               aria-live="polite">
            <h3 :class="{
              'upgrade-success': followupStatus === 'completed',
              'upgrade-note': followupStatus !== 'completed'
            }">
              <span v-if="followupStatus === 'completed'"
                    aria-hidden="true">✓ </span>
              {{ t('agentUpgrade.' + followupStatus, {
                version: confirmation.version
              }) }}
            </h3>

            <MaintenanceProgress
              v-if="followupBusy"
              :requested-at="requestedAt"
            />

            <p v-if="followupStatus === 'pending'">
              {{ t('agentUpgrade.waitingAgent') }}
            </p>

            <p v-if="followupStatus === 'accepted'">
              {{ t('agentUpgrade.reconnecting') }}
            </p>

            <p v-if="followupStatus === 'completed'">
              {{ t('agentUpgrade.targetConfirmed') }}
            </p>

            <p v-if="readError && !sending">
              {{ t('agentUpgrade.readError') }}
            </p>

            <p v-if="followupBusy && !sending">
              {{ t('agentUpgrade.closeContinues') }}
            </p>
          </div>

          <div class="maintenance-confirm-actions">
            <button type="button"
                    class="primary-button"
                    :disabled="sending"
                    @click="resetConfirmation">
              {{ t('common.close') }}
            </button>
          </div>
        </template>
      </template>
    </dialog>
</template>

<style scoped>
.agent-upgrade{
  display:flex;
  flex-direction:column;
  align-items:center;
  gap:6px;
  color:#e4c4a8;
  font-size:12px;
}
.agent-upgrade:empty{display:none}
.upgrade-followup{
  margin-top:20px;
  padding-top:16px;
  border-top:1px solid #63727a;
}
.upgrade-followup h3{
  margin:0 0 10px;
  font-size:17px;
}
.agent-upgrade-dialog{text-align:left}
.agent-upgrade-dialog .simulation-counts strong{
  overflow-wrap:anywhere;
}
.agent-upgrade>button{
  padding:7px 12px;
  border:1px solid #ca996e;
  border-radius:8px;
  background:#26363c;
  color:#f2bc90;
  font-size:12px;
  font-weight:700;
}
.agent-upgrade>button:disabled{opacity:.5}
.upgrade-success{color:#b4f0c7}
.upgrade-note{color:#efb17e}

/* G1.4 - Finition des commandes. */
.agent-upgrade>button{background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
.agent-upgrade>button:hover:not(:disabled){filter:brightness(1.09)}
</style>
