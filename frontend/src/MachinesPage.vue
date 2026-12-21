<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { language, t } from './i18n.js'
import { machineLabel, managerHostFirst } from './machinePresentation.js'
import ManagerHostMark from './ManagerHostMark.vue'
import AgentUpgradeNotice from './AgentUpgradeNotice.vue'
import { adminAgentInstallInfo, adminCreateAgentPairing, adminAgentPairingStatus, adminRevokeAgentPairing, ApiError } from './adminAuth.js'
import { startPairingStatusPoll } from './pairingStatusPoll.js'
import { buildAgentInstallCommand } from './agentInstallCommand.js'
import bootstrapSource from './agentInstallBootstrap.py?raw'

const props = defineProps({
  machines: { type: Array, required: true },
  csrfToken: { type: String, required: true },
})
const emit = defineEmits(['select-machine', 'unauthorized', 'associated'])

const search = ref('')
const status = ref('all')
const addOpen = ref(false)
const pairingPending = ref(false)
const pairingRevoking = ref(false)
let pairingTrackingId = ''
const installationCommand = ref('')
const pairingExpiresAt = ref('')
const pairingError = ref('')
const pairingCopied = ref(false)
const pairingCopyPending = ref(false)
const pairingCopyFeedback = ref('')
let copyFeedbackTimer = null
const pairingTrackingError = ref('')
let stopPairingPoll = null
let expiryTimer = null
let active = true
let pairingGeneration = 0

const connectedCount = computed(() => props.machines.filter((item) => item.connected).length)
const filteredMachines = computed(() => {
  const term = search.value.trim().toLocaleLowerCase(language.value)
  return managerHostFirst(props.machines.filter((item) => {
    if (status.value === 'online' && !item.connected) return false
    if (status.value === 'offline' && item.connected) return false
    return !term || [
      machineLabel(item), item.id,
      item.os || t('machines.distributionPending'), item.ip,
      item.managerHost ? t('machines.managerHost') : '',
    ].some((value) => value.toLocaleLowerCase(language.value).includes(term))
  }))
})

function clearFilters() {
  search.value = ''
  status.value = 'all'
}

function clearCopyFeedback() {
  if (copyFeedbackTimer !== null) clearTimeout(copyFeedbackTimer)
  copyFeedbackTimer = null
  pairingCopyFeedback.value = ''
}

function clearPairing() {
  pairingGeneration += 1
  pairingTrackingId = ''
  pairingRevoking.value = false

  if (stopPairingPoll !== null) stopPairingPoll()
  stopPairingPoll = null
  pairingTrackingError.value = ''

  if (expiryTimer !== null) clearTimeout(expiryTimer)
  expiryTimer = null
  installationCommand.value = ''
  pairingExpiresAt.value = ''
  pairingCopied.value = false
  pairingCopyPending.value = false
  clearCopyFeedback()
  pairingPending.value = false
}

async function revokeCurrentPairing() {
  const generation = pairingGeneration
  const trackingId = pairingTrackingId

  const isCurrent = () =>
    active && addOpen.value && generation === pairingGeneration

  pairingRevoking.value = true
  pairingError.value = ''

  // Ignore any status response issued before the revocation.
  if (stopPairingPoll !== null) stopPairingPoll()
  stopPairingPoll = null
  pairingTrackingError.value = ''

  try {
    const result = await adminRevokeAgentPairing(
      trackingId, props.csrfToken
    )

    if (!isCurrent()) return null

    if (result === 'consumed') {
      // Enrollment won the race. Never revoke the Agent identity.
      installationCommand.value = ''
      pairingCopied.value = false
      clearCopyFeedback()
      pairingError.value = 'add.pairingConsumed'
      trackPairing(trackingId, generation)
    }

    return result
  } catch (error) {
    if (!isCurrent()) return null

    if (error instanceof ApiError && error.status === 401) {
      clearPairing()
      emit('unauthorized')
      return null
    }

    // The request may have reached the Manager.
    // Keep the identifier for retry, but do not offer an uncertain command.
    installationCommand.value = ''
    pairingCopied.value = false
    clearCopyFeedback()
    pairingError.value = 'add.revocationFailed'
    trackPairing(trackingId, generation)

    return null
  } finally {
    if (isCurrent()) {
      pairingRevoking.value = false

      // Expiration may have occurred during the request.
      if (expiryTimer === null && pairingTrackingId) {
        schedulePairingExpiry(generation)
      }
    }
  }
}

async function toggleAdd() {
  if (!active || pairingPending.value ||
      pairingRevoking.value || pairingCopyPending.value) return

  if (addOpen.value && pairingTrackingId) {
    const generation = pairingGeneration
    const result = await revokeCurrentPairing()

    if (!active || !addOpen.value ||
        generation !== pairingGeneration || result === null) return
  }

  clearPairing()
  pairingError.value = ''
  addOpen.value = !addOpen.value
}

function schedulePairingExpiry(generation) {
  if (expiryTimer !== null) clearTimeout(expiryTimer)

  const remaining = Math.max(
    0, Date.parse(pairingExpiresAt.value) - Date.now()
  )

  expiryTimer = setTimeout(() => {
    if (!active || !addOpen.value ||
        generation !== pairingGeneration) return

    expiryTimer = null

    // Let the explicit revocation finish before clearing its state.
    if (pairingRevoking.value) return

    clearPairing()
    pairingError.value = 'add.expired'
  }, remaining)
}

function trackPairing(trackingId, generation) {
  const isCurrent = () => {
    if (!active || !addOpen.value ||
        generation !== pairingGeneration) return false

    if (Date.parse(pairingExpiresAt.value) <= Date.now()) {
      clearPairing()
      pairingError.value = 'add.expired'
      return false
    }

    return true
  }

  stopPairingPoll = startPairingStatusPoll({
    readStatus: signal => adminAgentPairingStatus(
      trackingId, props.csrfToken, signal
    ),

    onStatus(status) {
      if (!isCurrent()) return false

      pairingTrackingError.value = ''

      if (status === 'associated') {
        clearPairing()
        pairingError.value = ''
        addOpen.value = false
        emit('associated')
        return false
      }

      if (status === 'unavailable') {
        clearPairing()
        pairingError.value = 'add.trackingUnavailable'
        return false
      }

      return status === 'pending'
    },

    onError(error) {
      if (!isCurrent()) return false

      if (error instanceof ApiError && error.status === 401) {
        clearPairing()
        emit('unauthorized')
        return false
      }

      // Never interpret a communication error as a successful pairing.
      pairingTrackingError.value = 'add.trackingFailed'
      return true
    },
  })
}

async function generatePairing() {
  if (!active || !addOpen.value || pairingPending.value ||
      pairingRevoking.value || pairingCopyPending.value) return

  if (pairingTrackingId) {
    const previousGeneration = pairingGeneration
    const result = await revokeCurrentPairing()

    if (!active || !addOpen.value ||
        previousGeneration !== pairingGeneration ||
        result === null || result === 'consumed') return
  }

  clearPairing()
  pairingError.value = ''
  pairingPending.value = true

  const generation = pairingGeneration

  const isCurrent = () =>
    active && addOpen.value && generation === pairingGeneration

  try {
    // Retrieve the TLS certificate before issuing a short-lived code.
    const info = await adminAgentInstallInfo()
    if (!isCurrent()) return

    const result = await adminCreateAgentPairing(props.csrfToken)
    if (!isCurrent()) return

    const duration = Date.parse(result.expiresAt) - Date.now()

    if (duration <= 0) {
      pairingError.value = 'add.expired'
      return
    }

    pairingTrackingId = result.trackingId
    pairingExpiresAt.value = result.expiresAt

    schedulePairingExpiry(generation)

    trackPairing(result.trackingId, generation)

    installationCommand.value = buildAgentInstallCommand({
      origin: window.location.origin,
      certificatePEM: info.certificatePEM,
      code: result.code,
      language: language.value,
    }, bootstrapSource)
  } catch (error) {
    if (!isCurrent()) return

    if (error instanceof ApiError && error.status === 401) {
      clearPairing()
      emit('unauthorized')
      return
    }

    // Retain a known pairing identifier if command preparation failed.
    if (!pairingTrackingId) clearPairing()

    pairingError.value =
      error instanceof ApiError && error.status === 403
        ? 'add.accessDenied'
        : 'add.pairingFailed'
  } finally {
    if (isCurrent()) pairingPending.value = false
  }
}

async function copyInstallationCommand() {
  if (!active || !addOpen.value || !installationCommand.value ||
      pairingPending.value || pairingRevoking.value ||
      pairingCopyPending.value) return

  // Check again in case a background tab delayed the expiry timer.
  if (Date.parse(pairingExpiresAt.value) <= Date.now()) {
    clearPairing()
    pairingError.value = 'add.expired'
    return
  }

  const generation = pairingGeneration
  const isCurrent = () =>
    active && addOpen.value && generation === pairingGeneration

  clearCopyFeedback()
  pairingCopyPending.value = true
  pairingError.value = ''

  try {
    await navigator.clipboard.writeText(installationCommand.value)

    if (isCurrent()) {
      if (Date.parse(pairingExpiresAt.value) <= Date.now()) {
        clearPairing()
        pairingError.value = 'add.expired'
      } else {
        pairingCopyFeedback.value = pairingCopied.value
          ? 'add.commandCopiedAgain'
          : 'add.commandCopied'

        pairingCopied.value = true

        copyFeedbackTimer = setTimeout(() => {
          if (isCurrent()) clearCopyFeedback()
        }, 3000)
      }
    }
  } catch {
    if (isCurrent()) pairingError.value = 'add.copyFailed'
  } finally {
    if (isCurrent()) pairingCopyPending.value = false
  }
}

onBeforeUnmount(() => {
  active = false
  clearPairing()
})
</script>

<template>
  <section class="machines-page" aria-labelledby="machines-title">
    <div class="page-kicker"><span aria-hidden="true"></span>{{ t('machines.kicker') }}</div>
    <header class="inventory-intro">
      <div>
        <h1 id="machines-title">{{ t('machines.title') }}</h1>
        <p>{{ t('machines.subtitle') }}</p>
      </div>
      <div class="inventory-tally" :aria-label="t('machines.parkStatus')">
        <strong>{{ t(machines.length === 1 ? 'machines.monitoredCountOne' : 'machines.monitoredCount', { count: machines.length }) }}</strong>
        <span><i></i> {{ t(connectedCount === 1 ? 'machines.connectedCountOne' : 'machines.connectedCount', { count: connectedCount }) }}</span>
      </div>
    </header>

    <div class="inventory-tools">
      <label class="inventory-search">
        <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="10.5" cy="10.5" r="6.5"/><path d="m16 16 5 5"/></svg>
        <span class="visually-hidden">{{ t('machines.search') }}</span>
        <input v-model="search" type="search" autocomplete="off" :disabled="!machines.length" :placeholder="t('machines.searchPlaceholder')" />
      </label>
      <div class="inventory-tool-actions">
        <div class="inventory-filters" role="group" :aria-label="t('machines.filtersAria')">
          <button type="button" :disabled="!machines.length" :class="{ active: status === 'all' }" :aria-pressed="status === 'all'" @click="status = 'all'">{{ t('machines.all') }}</button>
          <button type="button" :disabled="!machines.length" :class="{ active: status === 'online' }" :aria-pressed="status === 'online'" @click="status = 'online'">{{ t('machines.online') }}</button>
          <button type="button" :disabled="!machines.length" :class="{ active: status === 'offline' }" :aria-pressed="status === 'offline'" @click="status = 'offline'">{{ t('machines.offline') }}</button>
        </div>
        <button class="inventory-add-button" type="button" :disabled="pairingPending || pairingRevoking || pairingCopyPending" :aria-expanded="addOpen" aria-controls="agent-pairing-panel" @click="toggleAdd"><span aria-hidden="true">+</span> {{ t('machines.addMachine') }}</button>
      </div>
    </div>

    <section v-if="addOpen" id="agent-pairing-panel" class="agent-pairing glass" :aria-label="t('add.title')">
      <header class="pairing-heading">
        <div><span class="pairing-kicker">HMA NEXT AGENT</span><h2>{{ t('add.title') }}</h2></div>
        <button type="button" class="pairing-close" :disabled="pairingPending || pairingRevoking || pairingCopyPending" @click="toggleAdd">{{ t('common.close') }} ×</button>
      </header>
      <p class="pairing-explainer">{{ t('add.pairingIntro') }}</p>
      <div class="pairing-step"><span class="pairing-index">01</span><div>
        <h3>{{ t('add.pairingStepOne') }}</h3>
        <p>{{ t('add.pairingStepOneHelp') }}</p>
        <button type="button" class="pairing-generate" :disabled="pairingPending || pairingRevoking || pairingCopyPending" @click="generatePairing">{{ t(pairingPending ? 'add.generating' : 'add.generateCode') }}</button>
        <div v-if="installationCommand" class="pairing-status" role="status">
          <span aria-hidden="true">✓</span>
          {{ t('add.codeGenerated', { time: new Date(pairingExpiresAt).toLocaleTimeString(language === 'fr' ? 'fr-FR' : 'en-GB', { hour: '2-digit', minute: '2-digit' }) }) }}
        </div>
        <p v-if="pairingRevoking" role="status">{{ t('add.revoking') }}</p>
        <p v-if="pairingError" class="pairing-error" role="alert">{{ t(pairingError) }}</p>
      </div></div>
      <div class="pairing-step"><span class="pairing-index">02</span><div>
        <h3>{{ t('add.pairingStepTwo') }}</h3>
        <p>{{ t('add.pairingStepTwoHelp') }}</p>
        <p v-if="installationCommand" class="pairing-ready" role="status">{{ pairingCopyFeedback ? '✓ ' : '' }}{{ t(pairingCopyFeedback || 'add.commandReady') }}</p>
        <button
          type="button"
          class="pairing-copy-command"
          :disabled="!installationCommand || pairingPending || pairingCopyPending || pairingRevoking"
          :aria-busy="pairingCopyPending"
          @click="copyInstallationCommand"
        >{{ t(pairingCopied ? 'add.copyCommandAgain' : 'add.copyCommand') }}</button>
      </div></div>
      <p v-if="pairingTrackingError" class="pairing-error" role="status">{{ t(pairingTrackingError) }}</p>
      <p class="pairing-footnote">{{ t('add.pairingNote') }}</p>
    </section>

    <section class="inventory-ledger" :aria-label="t('machines.listAria')">
      <div class="ledger-topline">
        <div><span class="copper-mark"></span><strong>{{ t('machines.registry') }}</strong></div>
        <span>{{ t(filteredMachines.length > 1 ? 'machines.resultMany' : 'machines.resultOne', { count: filteredMachines.length }) }}</span>
      </div>
      <div class="ledger-head" aria-hidden="true">
        <span>{{ t('machines.machine') }}</span><span>{{ t('machines.distribution') }}</span><span>{{ t('machines.ip') }}</span><span>{{ t('machines.agent') }}</span><span>{{ t('common.updates') }}</span><span></span>
      </div>
      <div v-if="filteredMachines.length" class="ledger-body">
        <button
          v-for="(item, index) in filteredMachines"
          :key="item.id"
          type="button"
          class="ledger-row"
          :class="{ 'row-offline': !item.connected }"
          :aria-label="t('machines.openAria', { name: machineLabel(item) }) + (item.managerHost ? ' — ' + t('machines.managerHost') : '')"
          @click="emit('select-machine', item)"
        >
          <span class="ledger-machine">
            <span class="row-index">{{ String(index + 1).padStart(2, '0') }}</span>
            <span class="row-machine-icon" aria-hidden="true"><svg viewBox="0 0 26 26"><rect x="4" y="4" width="18" height="8" rx="1.5"/><rect x="4" y="15" width="18" height="8" rx="1.5"/><path d="M8 8h.1M8 19h.1" stroke-width="2.7"/></svg></span>
            <span class="ledger-machine-name">
              <strong>{{ machineLabel(item) }}</strong>
              <ManagerHostMark v-if="item.managerHost" />
              <span v-if="item.maintenanceActivity" class="ledger-activity">
                <span class="ledger-activity-dot" aria-hidden="true"></span>
                {{ t('activity.' + item.maintenanceActivity) }}
              </span>
            </span>
          </span>
          <span class="ledger-os" :data-label="t('machines.distribution')">{{ item.os || t('machines.distributionPending') }}</span>
          <span class="ledger-ip" :data-label="t('machines.ip')">{{ item.ip }}</span>
          <span class="ledger-status" :class="{ offline: !item.connected }" :data-label="t('machines.agent')">
            <span class="green-dot"></span>
            <span class="ledger-status-details">
              <strong>{{ t(item.pendingAgent ? 'machines.awaitingAgent' : item.connected ? 'common.connected' : 'common.offline') }}</strong>
              <small>{{ t('machines.agentVersion', { version: item.agentVersion ?? '—' }) }}</small>
              <AgentUpgradeNotice
                v-if="item.agentUpgradeVersion"
                :version="item.agentUpgradeVersion"
              />
            </span>
          </span>
          <span class="ledger-updates" :data-label="t('common.updates')">
            <strong :class="{ 'updates-empty': item.updates === 0, 'updates-unknown': item.updates == null }">{{ item.updates ?? '—' }}</strong>
            <small v-if="item.security != null">{{ t('machines.securityCount', { count: item.security }) }}</small>
            <small v-else-if="item.updates != null">{{ t('machines.securityUnknown') }}</small>
            <small v-else>{{ t('common.unavailable') }}</small>
          </span>
          <span class="ledger-arrow" aria-hidden="true">↗</span>
        </button>
      </div>
      <div v-else-if="!machines.length" class="ledger-empty" role="status">
        <strong>{{ t('machines.emptyFleet') }}</strong>
        <p>{{ t('machines.emptyDescription') }}</p>
      </div>
      <div v-else class="ledger-empty">
        <strong>{{ t('machines.noneFound') }}</strong>
        <p>{{ t('machines.trySearch') }}</p>
        <button type="button" @click="clearFilters">{{ t('machines.clearFilters') }}</button>
      </div>
      <div v-if="machines.length" class="ledger-footer"><span><span class="footer-marker"></span>{{ t('machines.selectRow') }}</span></div>
    </section>
  </section>
</template>

<style scoped>
.machines-page{padding-top:12px}
.agent-pairing{margin:-1px 0 25px;padding:25px 29px;border-color:#bd987c;background:var(--hma-panel-light),linear-gradient(135deg,#3b535a,#293f47 78%)}
.pairing-heading{display:flex;align-items:flex-start;justify-content:space-between;gap:18px}
.pairing-kicker{display:block;color:#e8a878;letter-spacing:.17em;font-size:10px;font-weight:800;margin-bottom:7px}
.pairing-heading h2{font-size:26px;color:#fff8f1}
.pairing-close{padding:8px 12px;border:1px solid #78878a;border-radius:8px;background:#213238;color:#f4e7db;font-size:12px;font-weight:800}
.pairing-explainer{margin:14px 0 23px;max-width:770px;color:#cdd8d8;font-size:14px;line-height:1.6}
.pairing-step{display:flex;align-items:flex-start;gap:15px;margin:19px 0}
.pairing-index{display:grid;place-items:center;flex:0 0 35px;width:35px;height:35px;border:1px solid #ba916d;border-radius:9px;color:#f3bd90;font-size:13px;font-weight:800;background:#243039}
.pairing-step>div{min-width:0;flex:1}
.pairing-step h3{font-size:17px;color:#fff8f0;margin:5px 0 7px}
.pairing-step p{color:#c6d1d1;font-size:13px;line-height:1.55}
.pairing-generate{margin:15px 0 0;padding:11px 19px;border:1px solid #f1bc90;border-radius:9px;background:linear-gradient(#eab37e,#d48e58);color:#18272e;font-size:13px;font-weight:850}
.pairing-status{display:flex;align-items:center;gap:9px;margin-top:15px;color:#b5dec4;font-size:13px;font-weight:750}
.pairing-ready{margin-top:13px;color:#b5dec4!important;font-weight:750}
.pairing-copy-command{margin-top:12px;padding:12px 20px;border:1px solid #879fa9;border-radius:9px;background:#344e58;color:#fff8f1;font-size:13px;font-weight:850}
.pairing-copy-command:disabled,.pairing-generate:disabled{opacity:.45;cursor:not-allowed}
.pairing-error{margin-top:14px!important;color:#ffd7d1!important;font-weight:750}
.pairing-footnote{margin-top:19px;padding-top:15px;border-top:1px solid #6b7879;color:#c8d2d0;font-size:12px;line-height:1.6}
.inventory-intro{display:flex;justify-content:space-between;align-items:flex-end;gap:30px;margin-bottom:43px}
.inventory-intro h1{color:#fff9f3;font-size:var(--hma-page-title-size);line-height:1.12}
.inventory-intro p{color:#ccd2d2;font-size:var(--hma-page-subtitle-size);margin-top:10px}
.inventory-tally{display:flex;flex-direction:column;align-items:flex-end;gap:8px;flex:0 0 auto;padding-bottom:6px}
.inventory-tally strong{font-size:17px;color:#f5ede6;font-weight:750}
.inventory-tally span{font-size:13px;color:#b4f0c7;font-weight:800;white-space:nowrap}
.inventory-tally i{display:inline-block;width:8px;height:8px;border-radius:50%;margin-right:5px;background:#87e1a8;box-shadow:0 0 9px #8ceab17d}
.inventory-tools{display:flex;align-items:center;justify-content:space-between;gap:22px;margin-bottom:19px}
.inventory-tool-actions{display:flex;align-items:center;justify-content:flex-end;gap:12px;flex-wrap:wrap}
.inventory-add-button{display:inline-flex;align-items:center;justify-content:center;gap:9px;min-height:51px;white-space:nowrap;padding:10px 15px;border:1px solid #edb47b;border-radius:10px;color:#17272d;background:linear-gradient(180deg,#eab47f,#d68f58);font-size:13px;font-weight:850;box-shadow:0 5px 12px #06101577,inset 0 1px 0 #fff1da70}
.inventory-add-button>span{font-size:24px;line-height:1;font-weight:500}
.inventory-add-button:hover:not(:disabled){filter:brightness(1.08)}
.inventory-add-button:disabled{opacity:.55;cursor:not-allowed;box-shadow:none}
.inventory-add-button:focus-visible{outline:2px solid #fff0d7;outline-offset:3px}
.inventory-search{display:flex;align-items:center;gap:13px;flex:1;min-width:250px;max-width:600px;height:53px;padding:0 18px;border-radius:10px;background:#16232a99;border:1px solid #65777d;box-shadow:inset 0 2px 4px #09121955}
.inventory-search:focus-within{border-color:#dfaa7f;box-shadow:0 0 0 2px #e8a66e33}
.inventory-search svg{width:20px;height:20px;flex:0 0 20px;fill:none;stroke:#efb27e;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
.inventory-search input{width:100%;border:0;outline:0;background:transparent;color:#fff9f2;font-size:14px;min-width:0}
.inventory-search input::placeholder{color:#aebdbf;opacity:1}
.inventory-search input::-webkit-search-cancel-button{cursor:pointer}
.inventory-filters{display:inline-flex;align-items:center;gap:4px;border:1px solid #63797e;border-radius:11px;padding:5px;background:#172b32dd;flex:0 0 auto}
.inventory-filters button{border:1px solid transparent;background:transparent;border-radius:7px;color:#bfc9c9;padding:10px 16px;font-size:13px;font-weight:750;white-space:nowrap}
.inventory-filters button:hover{color:#f5e5d8;background:#354d55}
.inventory-filters button.active{color:var(--hma-copper-text);background:var(--hma-copper-face);border-color:var(--hma-copper-edge);box-shadow:var(--hma-copper-shadow)}
.inventory-filters button.active:hover:not(:disabled){border-color:var(--hma-selected-hover-edge);box-shadow:var(--hma-selected-hover-shadow)}
.inventory-ledger{border:1px solid var(--hma-panel-edge);border-radius:17px;overflow:hidden;background:var(--hma-panel-light),linear-gradient(120deg,#304750f0,#233942ed);box-shadow:var(--hma-panel-shadow)}
.ledger-topline{display:flex;align-items:center;justify-content:space-between;gap:20px;padding:24px 29px;background:var(--hma-panel-light),linear-gradient(100deg,#47616ab0,#344b5377);border-bottom:1px solid #73898d}
.ledger-topline>div{display:flex;align-items:center;gap:14px}
.ledger-topline strong{font-size:21px;font-weight:800;color:#fff9f4}
.copper-mark{height:22px;width:4px;border-radius:3px;background:#e8a46b;box-shadow:0 0 10px #e8a46b44}
.ledger-topline>span{font-size:12px;color:#c6d0cf;text-transform:uppercase;letter-spacing:.09em;white-space:nowrap}
.ledger-head,.ledger-row{display:grid;grid-template-columns:minmax(210px,2.1fr) minmax(175px,1.55fr) minmax(128px,1.05fr) minmax(112px,1fr) minmax(108px,.78fr) 28px;column-gap:17px;align-items:center}
.ledger-head{padding:17px 25px;color:#aababe;text-transform:uppercase;letter-spacing:.1em;font-size:10px;font-weight:800;border-bottom:1px solid #5a6b70;background:#1a2a31a8}
.ledger-row{width:100%;text-align:left;padding:18px 25px;border:0;border-bottom:1px solid #53656c;background:transparent;color:#ebedeb;min-height:86px;transition:background .18s ease,box-shadow .18s ease}
.ledger-row:last-child{border-bottom:0}
.ledger-row:hover{background:#48616b9c;box-shadow:inset 4px 0 0 #ecac75}
.ledger-row:focus-visible{outline:3px solid #f3b67f;outline-offset:-3px}
.ledger-machine{display:flex;align-items:center;gap:11px;min-width:0}
.row-index{font-family:Georgia,"Times New Roman",serif;color:#e1a36f;font-size:15px;flex:0 0 23px}
.row-machine-icon{display:flex;align-items:center;color:#ebb17e;flex:0 0 25px}
.row-machine-icon svg{width:24px;height:24px;fill:none;stroke:currentColor;stroke-width:1.65;stroke-linecap:round}
.ledger-machine-name{display:flex;flex-direction:column;align-items:flex-start;gap:4px;min-width:0}
.ledger-activity{display:inline-flex;align-items:center;gap:6px;max-width:100%;padding:4px 8px;border:1px solid #b88962;border-radius:13px;background:#563b2d;color:#fff1df;font-size:11px;line-height:1.2;font-weight:700;overflow-wrap:anywhere}
.ledger-activity-dot{width:6px;height:6px;border-radius:50%;background:#f5bd88;flex:0 0 auto}
.ledger-machine strong{font-size:16px;font-weight:800;line-height:1.3;color:#fff9f2;overflow-wrap:anywhere}
.ledger-os{color:#d5dddc;font-size:13px}
.ledger-ip{color:#b3c6cb;font-size:13px;font-variant-numeric:tabular-nums}
.ledger-status{display:inline-flex;align-items:center;gap:9px;color:#b4f0c7;font-size:13px;font-weight:750;white-space:nowrap}
.ledger-status-details{display:flex;flex-direction:column;gap:3px;min-width:0}
.ledger-status-details strong{font-size:13px;font-weight:750;line-height:1.2}
.ledger-status-details small{font-size:11px;font-weight:500;line-height:1.3;color:#bcc9cb}
.ledger-status.offline{color:#dfad9f}
.ledger-status .green-dot{width:9px;height:9px}
.ledger-updates{display:flex;flex-direction:column;align-items:flex-start;gap:2px}
.ledger-updates strong{font-size:23px;line-height:1.1;font-weight:800;color:#f4bb8a;font-variant-numeric:tabular-nums}
.ledger-updates strong.updates-empty{color:#b8e3c5}
.ledger-updates strong.updates-unknown{color:#9eafb5}
.ledger-updates small{font-size:11px;color:#bfc8c9;white-space:nowrap}
.ledger-arrow{font-size:22px;color:#efb17e;text-align:right;transition:transform .18s ease}
.ledger-row:hover .ledger-arrow{transform:translate(3px,-3px)}
.ledger-footer{padding:18px 29px;background:#17282fcc;border-top:1px solid #56696e;color:#aebdbf;font-size:12px}
.ledger-footer>span{display:flex;align-items:center;gap:10px}
.footer-marker{width:7px;height:7px;display:inline-block;border:1px solid #dc9b69;transform:rotate(45deg)}
.ledger-empty{padding:60px 20px;text-align:center}
.ledger-empty strong{font-size:19px;color:#fff9f4}
.ledger-empty p{font-size:14px;color:#bdcacc;margin:12px 0 22px}
.ledger-empty button{background:transparent;border:1px solid #ca996e;border-radius:9px;color:#f2bc90;font-weight:700;padding:10px 16px}
.visually-hidden{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
@media(max-width:900px){.inventory-tools{position:sticky;top:0;z-index:4;padding:12px 0;background:linear-gradient(180deg,#1d2b31 0%,#1d2b31 89%,#1d2b31eb 100%);box-shadow:0 10px 16px #07121688}}
@media(max-width:1250px){.inventory-tools{align-items:stretch;flex-direction:column}.inventory-search{max-width:none}.inventory-tool-actions{justify-content:space-between}.ledger-head,.ledger-row{grid-template-columns:minmax(175px,2fr) minmax(145px,1.4fr) minmax(115px,1fr) minmax(95px,.9fr) minmax(80px,.75fr) 20px;gap:10px;padding-left:17px;padding-right:17px}.row-index{display:none}}
@media(max-width:1050px){.ledger-head{display:none}.ledger-row{grid-template-columns:minmax(0,1.7fr) minmax(0,1.2fr) minmax(0,1.1fr) 28px;gap:12px 22px;padding:20px 23px}.ledger-machine{grid-column:1/3}.ledger-os{grid-column:1/2}.ledger-ip{grid-column:2/3}.ledger-status{grid-column:3/4;grid-row:1}.ledger-updates{grid-column:3/4;grid-row:2}.ledger-arrow{grid-column:4;grid-row:1/3}.ledger-updates{align-items:flex-start}.row-index{display:inline}}
@media(max-width:680px){.inventory-intro{align-items:flex-start;flex-direction:column;gap:17px;margin-bottom:30px}.inventory-intro p{font-size:15px}.inventory-tally{align-items:flex-start}.inventory-tools{gap:12px}.inventory-search{min-width:0}.inventory-search input{font-size:12px}.inventory-filters{width:100%;justify-content:space-between}.inventory-filters button{padding:9px 10px;font-size:11px;flex:1}.ledger-topline{padding:20px}.ledger-topline strong{font-size:17px}.ledger-row{grid-template-columns:minmax(0,1fr) auto;gap:10px;padding:19px 18px}.ledger-machine{grid-column:1;grid-row:1;gap:8px}.row-index{display:none}.ledger-machine strong{font-size:16px}.ledger-os,.ledger-ip{grid-column:1;grid-row:auto;font-size:12px}.ledger-status{grid-column:2;grid-row:1;font-size:11px}.ledger-updates{grid-column:2;grid-row:2/4;text-align:right;align-items:flex-end}.ledger-arrow{display:none}.ledger-footer{padding:16px 18px;line-height:1.5}}
@media(max-width:680px){.inventory-tool-actions{gap:9px}.inventory-add-button{width:100%}}
@media(max-width:680px){.agent-pairing{padding:22px 17px}.pairing-heading{align-items:flex-start}.pairing-heading h2{font-size:22px}.pairing-copy-command{width:100%}}

/* G1.4 - Finition des commandes. */
.inventory-add-button,.pairing-generate,.pairing-copy-command:not(:disabled){background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
.pairing-close,.ledger-empty button{background:var(--hma-secondary-face);border-color:var(--hma-secondary-edge);color:var(--hma-secondary-text);box-shadow:var(--hma-secondary-shadow)}
.pairing-generate:hover:not(:disabled),.pairing-copy-command:hover:not(:disabled),.pairing-close:hover:not(:disabled),.ledger-empty button:hover:not(:disabled){filter:brightness(1.09)}
.inventory-add-button:disabled{box-shadow:none}
</style>
