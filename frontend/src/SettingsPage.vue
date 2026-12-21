<script setup>
import { computed, onMounted, ref } from 'vue'
import { adminAPTSettings, adminSaveAPTSettings, sameAPTSettings, adminAgentAvailability, adminSaveAgentAvailability, ApiError } from './adminAuth.js'
import ManagerHostMark from './ManagerHostMark.vue'
import { machineLabel } from './machinePresentation.js'
import { language, languages, setLanguage, t } from './i18n.js'

const props = defineProps({
  csrfToken: { type: String, required: true },
  machines: { type: Array, required: true },
  inventoryReady: { type: Boolean, required: true },
})

const emit = defineEmits(['unauthorized'])

const hasPolicy = computed(() => availabilitySaved.value !== null)
const aptSaved = ref(null)
const aptDraft = ref(null)
const aptLoading = ref(true)
const aptSaving = ref(false)
const aptConfirmed = ref(false)
const aptUncertain = ref(false)
const aptError = ref('')

const aptEditable = computed(() =>
  !!aptDraft.value && !aptLoading.value &&
  !aptSaving.value && !aptUncertain.value)

const aptDirty = computed(() =>
  !!aptSaved.value && !!aptDraft.value &&
  !sameAPTSettings(aptSaved.value, aptDraft.value))

const refreshEnabled = computed(() => aptDraft.value?.refresh_enabled === true)
const refreshEvery = computed(() => aptDraft.value?.refresh_every_hours ?? '')
const readEvery = computed(() => aptDraft.value?.read_every_hours ?? '')

function aptEdited() {
  aptConfirmed.value = false
}

async function loadAPT() {
  if (aptSaving.value) return
  aptLoading.value = true
  aptConfirmed.value = false
  aptError.value = ''
  try {
    const settings = await adminAPTSettings()
    aptSaved.value = { ...settings }
    aptDraft.value = { ...settings }
    aptUncertain.value = false
  } catch (err) {
    aptUncertain.value = true
    if (err instanceof ApiError && err.status === 401) {
      emit('unauthorized')
    } else {
      aptError.value = 'settings.aptLoadError'
    }
  } finally {
    aptLoading.value = false
  }
}

function cancelAPT() {
  if (!aptEditable.value || !aptDirty.value) return
  aptDraft.value = { ...aptSaved.value }
  aptConfirmed.value = false
}

async function saveAPT() {
  if (!aptEditable.value || !aptDirty.value) return
  aptSaving.value = true
  aptConfirmed.value = false
  aptError.value = ''

  try {
    const settings = await adminSaveAPTSettings(
      { ...aptDraft.value }, props.csrfToken)
    aptSaved.value = { ...settings }
    aptDraft.value = { ...settings }
    aptConfirmed.value = true
  } catch (err) {
    aptUncertain.value = true
    if (err instanceof ApiError && err.status === 401) {
      emit('unauthorized')
    } else {
      aptError.value = 'settings.aptSaveError'
    }
  } finally {
    aptSaving.value = false
  }
}

onMounted(loadAPT)

const availabilitySaved = ref(null)
const availabilityDraft = ref(null)
const availabilityLoading = ref(true)
const availabilitySaving = ref(false)
const availabilityConfirmed = ref(false)
const availabilityUncertain = ref(false)
const availabilityError = ref('')

const availabilityEditable = computed(() =>
  availabilityDraft.value !== null &&
  !availabilityLoading.value &&
  !availabilitySaving.value &&
  !availabilityUncertain.value)

const availabilityDirty = computed(() =>
  availabilitySaved.value !== null &&
  availabilityDraft.value !== availabilitySaved.value)

async function loadAvailability() {
  if (availabilitySaving.value) return
  availabilityLoading.value = true
  availabilityError.value = ''
  availabilityConfirmed.value = false
  try {
    const seconds = await adminAgentAvailability()
    availabilitySaved.value = seconds
    availabilityDraft.value = seconds
    availabilityUncertain.value = false
  } catch (err) {
    availabilityUncertain.value = true
    if (err instanceof ApiError && err.status === 401) {
      emit('unauthorized')
    } else {
      availabilityError.value = 'settings.availabilityLoadError'
    }
  } finally {
    availabilityLoading.value = false
  }
}

function cancelAvailability() {
  availabilityDraft.value = availabilitySaved.value
  availabilityConfirmed.value = false
}

async function saveAvailability() {
  if (!availabilityEditable.value || !availabilityDirty.value) return
  availabilitySaving.value = true
  availabilityConfirmed.value = false
  availabilityError.value = ''
  try {
    const seconds = await adminSaveAgentAvailability(
      availabilityDraft.value, props.csrfToken)
    availabilitySaved.value = seconds
    availabilityDraft.value = seconds
    availabilityConfirmed.value = true
  } catch (err) {
    availabilityUncertain.value = true
    if (err instanceof ApiError && err.status === 401) {
      emit('unauthorized')
    } else {
      availabilityError.value = 'settings.aptSaveError'
    }
  } finally {
    availabilitySaving.value = false
  }
}

onMounted(loadAvailability)

const managerHost = computed(() =>
  props.machines.find(item => item.managerHost) ?? null)

</script>

<template>
  <section class="settings-page" aria-labelledby="settings-page-title">
    <header class="settings-intro">
      <div>
        <div class="page-kicker"><span aria-hidden="true"></span>{{ t('settings.kicker') }}</div>
        <h1 id="settings-page-title">{{ t('settings.title') }}</h1>
        <p>{{ t('settings.subtitle') }}</p>
      </div>
      <div class="settings-scope"><span class="settings-scope-light" :class="{ 'is-inactive': !hasPolicy }"></span><div><strong>{{ t('settings.globalPolicy') }}</strong><small>{{ t('settings.oneForAll') }}</small></div></div>
    </header>


    <div class="settings-content-scroll">
      <div class="settings-columns">
        <div class="settings-column">
          <div class="settings-section-title"><span class="settings-title-line"></span><h2>{{ t('settings.repoManagement') }}</h2><span class="settings-title-rule"></span></div>
          <div class="settings-panel">
            <div class="settings-panel-heading"><div><p>{{ t('settings.frequencyAll') }}</p></div></div>

            <div class="settings-row">
              <div class="settings-row-description"><strong>{{ t('settings.refresh') }}</strong><p>{{ t('settings.refreshHelp') }}</p></div>
              <div class="settings-row-actions">
                <span class="settings-choice-caption" :class="{ off: !refreshEnabled }">{{ t(!aptDraft ? 'settings.notConfigured' : refreshEnabled ? 'settings.enabledF' : 'settings.disabledF') }}</span>
                <button type="button" class="settings-switch" :class="{ enabled: refreshEnabled }" role="switch" :aria-checked="refreshEnabled" :aria-label="t('settings.toggleRefresh')" :disabled="!aptEditable" @click="aptDraft.refresh_enabled = !refreshEnabled; aptEdited()"><span></span></button>
              </div>
            </div>
            <div class="settings-row settings-row-inset" :class="{ 'settings-row-disabled': !refreshEnabled }">
              <div class="settings-row-description"><strong>{{ t('settings.refreshFrequency') }}</strong><p>{{ t('settings.refreshInterval') }}</p></div>
              <label class="settings-select-wrap"><span class="sr-only">{{ t('settings.refreshFrequency') }}</span><select :value="refreshEvery" :disabled="!aptEditable || !refreshEnabled" @change="aptDraft.refresh_every_hours = Number($event.target.value); aptEdited()"><option value="" disabled>{{ t('settings.notConfigured') }}</option><option value="6">{{ t('common.hours', { count: 6 }) }}</option><option value="12">{{ t('common.hours', { count: 12 }) }}</option><option value="24">{{ t('common.hours', { count: 24 }) }}</option><option value="48">{{ t('common.hours', { count: 48 }) }}</option></select><span class="settings-select-chevron">⌄</span></label>
            </div>
            <div class="settings-row">
              <div class="settings-row-description"><strong>{{ t('settings.cacheRead') }}</strong><p>{{ t('settings.cacheHelp') }}</p></div>
              <label class="settings-select-wrap"><span class="sr-only">{{ t('settings.cacheFrequency') }}</span><select :value="readEvery" :disabled="!aptEditable" @change="aptDraft.read_every_hours = Number($event.target.value); aptEdited()"><option value="" disabled>{{ t('settings.notConfigured') }}</option><option value="1">{{ t('common.hourOne') }}</option><option value="3">{{ t('common.hours', { count: 3 }) }}</option><option value="6">{{ t('common.hours', { count: 6 }) }}</option></select><span class="settings-select-chevron">⌄</span></label>
            </div>
            <div class="apt-settings-footer">
              <p v-if="aptLoading" role="status">{{ t('settings.aptLoading') }}</p>
              <p v-else-if="aptError" class="apt-settings-error" role="alert">{{ t(aptError) }}</p>
              <p v-else-if="aptDirty" class="apt-settings-warning" role="status">⚠ {{ t('settings.aptDirty') }}</p>
              <p v-else-if="aptConfirmed" class="apt-settings-success" role="status">✓ {{ t('settings.aptSaved') }}</p>

              <div class="apt-settings-actions">
                <button v-if="aptUncertain" type="button" class="apt-settings-cancel"
                  :disabled="aptLoading || aptSaving" @click="loadAPT">{{ t('settings.aptReload') }}</button>
                <template v-else>
                  <button type="button" class="apt-settings-cancel"
                    :disabled="!aptEditable || !aptDirty" @click="cancelAPT">{{ t('common.cancel') }}</button>
                  <button type="button" class="apt-settings-save"
                    :disabled="!aptEditable || !aptDirty" @click="saveAPT">{{ t(aptSaving ? 'settings.aptSaving' : 'settings.aptSave') }}</button>
                </template>
              </div>
            </div>
          </div>
        </div>

        <div class="settings-column">
          <div class="settings-section-title"><span class="settings-title-line"></span><h2>{{ t('settings.availability') }}</h2><span class="settings-title-rule"></span></div>
          <div class="settings-panel settings-agent-panel">
            <div class="settings-panel-heading"><div><p>{{ t('settings.offlineHelp') }}</p></div></div>
            <div class="settings-agent-visual">
              <span class="settings-agent-pulse"></span>
              <div>
                <strong>{{ t('settings.connectionWatch') }}</strong>
                <small>{{ t('settings.watchOn') }}</small>
              </div>
            </div>

            <div class="settings-row settings-agent-delay">
              <div class="settings-row-description">
                <strong>{{ t('settings.offlineAfter') }}</strong>
                <p>{{ t('settings.noCommunication') }}</p>
              </div>
              <label class="settings-select-wrap">
                <span class="sr-only">{{ t('settings.offlineDelay') }}</span>
                <select
                  :value="availabilityDraft ?? ''"
                  :disabled="!availabilityEditable"
                  @change="availabilityDraft = Number($event.target.value); availabilityConfirmed = false">
                  <option value="" disabled>{{ t('settings.notConfigured') }}</option>
                  <option v-for="seconds in [60, 75, 90]" :key="seconds" :value="seconds">
                    {{ t('settings.offlineSeconds', { count: seconds }) }}
                  </option>
                </select>
                <span class="settings-select-chevron">⌄</span>
              </label>
            </div>

            <div class="apt-settings-footer">
              <p v-if="availabilityLoading" role="status">{{ t('settings.availabilityLoading') }}</p>
              <p v-else-if="availabilityError" class="apt-settings-error" role="alert">{{ t(availabilityError) }}</p>
              <p v-else-if="availabilityDirty" class="apt-settings-warning" role="status">⚠ {{ t('settings.aptDirty') }}</p>
              <p v-else-if="availabilityConfirmed" class="apt-settings-success" role="status">✓ {{ t('settings.aptSaved') }}</p>

              <div class="apt-settings-actions">
                <button v-if="availabilityUncertain" type="button" class="apt-settings-cancel"
                  :disabled="availabilityLoading || availabilitySaving"
                  @click="loadAvailability">{{ t('settings.aptReload') }}</button>
                <template v-else>
                  <button type="button" class="apt-settings-cancel"
                    :disabled="!availabilityEditable || !availabilityDirty"
                    @click="cancelAvailability">{{ t('common.cancel') }}</button>
                  <button type="button" class="apt-settings-save"
                    :disabled="!availabilityEditable || !availabilityDirty"
                    @click="saveAvailability">{{ t(availabilitySaving ? 'settings.aptSaving' : 'settings.aptSave') }}</button>
                </template>
              </div>
            </div>
          </div>
        </div>

        <div class="settings-column">
          <div class="settings-section-title"><span class="settings-title-line"></span><h2>{{ t('settings.languageTitle') }}</h2><span class="settings-title-rule"></span></div>
          <div class="settings-panel settings-language-panel">
            <div class="settings-language-row">
              <div><strong>{{ t('settings.languageLabel') }}</strong><p>{{ t('settings.languageHelp') }}</p></div>
              <div class="settings-language-options" role="group" :aria-label="t('settings.languageLabel')">
                <button v-for="choice in languages" :key="choice.code" type="button" :class="{ active: language === choice.code }" :aria-pressed="language === choice.code" @click="setLanguage(choice.code)">{{ choice.nativeName }}</button>
              </div>
            </div>
            <small class="settings-language-foot">{{ t('settings.languageFuture') }}</small>
          </div>
        </div>

        <div class="settings-column">
          <div class="settings-section-title">
            <span class="settings-title-line"></span>
            <h2>{{ t('machines.managerHost') }}</h2>
            <span class="settings-title-rule"></span>
          </div>
          <div class="settings-panel">
            <div class="settings-panel-heading">
              <div><p>{{ t('settings.hostHelp') }}</p></div>
            </div>
            <div class="settings-row settings-host-row" role="status">
              <div v-if="!inventoryReady" class="settings-row-description">
                <p>{{ t('settings.hostInventoryUnavailable') }}</p>
              </div>
              <template v-else-if="managerHost">
                <div class="settings-row-description">
                  <strong>{{ machineLabel(managerHost) }}</strong>
                  <p>{{ managerHost.ip }}</p>
                </div>
                <ManagerHostMark />
              </template>
              <div v-else class="settings-row-description">
                <p>{{ t('settings.hostNone') }}</p>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.sr-only{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
.settings-page{min-height:0;display:flex;flex-direction:column;color:#f7f4ef}
.settings-intro{display:flex;align-items:flex-end;justify-content:space-between;gap:22px;margin:4px 0 27px;flex-shrink:0}
.settings-intro h1{font-family:Georgia,'Times New Roman',serif;font-size:var(--hma-page-title-size);font-weight:740;letter-spacing:-.035em;line-height:1.12;margin:0 0 10px}
.settings-intro p{color:#c9d1d1;font-size:var(--hma-page-subtitle-size);line-height:1.5}
.settings-scope{display:flex;align-items:center;gap:12px;border:1px solid #617a70;border-radius:14px;background:linear-gradient(115deg,#23443b77,#293e4477);padding:13px 18px;min-width:270px;margin-bottom:6px}
.settings-scope-light,.settings-agent-pulse{display:block;width:11px;height:11px;border-radius:50%;background:#86e3a8;box-shadow:0 0 12px #88e6af8a;flex-shrink:0}
.is-inactive{background:#87979c;box-shadow:none}
.settings-scope strong,.settings-scope small{display:block}.settings-scope strong{font-size:15px}.settings-scope small{color:#b6cbc3;font-size:11px;margin-top:3px}







.settings-content-scroll{flex:1;min-height:0;overflow-x:hidden;overflow-y:auto;overscroll-behavior-y:contain;padding:0 8px 28px 1px;scrollbar-width:thin;scrollbar-color:#a1785f #1b2b33}
.settings-content-scroll::-webkit-scrollbar{width:9px}.settings-content-scroll::-webkit-scrollbar-track{background:#1b2b33}.settings-content-scroll::-webkit-scrollbar-thumb{background:#896b5c;border-radius:9px;border:2px solid #1b2b33}
.settings-columns{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:25px;align-items:start}
.settings-column{min-width:0}.settings-section-title{display:flex;align-items:center;gap:13px;margin:5px 0 17px;min-width:0}
.settings-title-line{width:36px;height:3px;background:#e9a56e;flex-shrink:0}.settings-section-title h2{font-size:25px;letter-spacing:-.025em;white-space:normal;font-weight:800}
.settings-title-rule{height:1px;background:#55666a;flex:1;min-width:10px}
.settings-panel{border:1px solid #61767c;border-radius:21px;background:linear-gradient(127deg,#35474eeb,#293b43e3 62%,#24353ce8);box-shadow:0 17px 30px #07101575,inset 0 1px 0 #ffffff17;overflow:hidden}
.settings-panel-heading{display:flex;gap:17px;align-items:center;padding:24px 25px 22px;border-bottom:1px solid #637479}

.settings-panel-heading p{font-size:12px;color:#c2cbcd;line-height:1.4}
.settings-row{display:flex;align-items:center;justify-content:space-between;gap:15px;padding:21px 25px;border-bottom:1px solid #617277;min-height:93px}
.settings-row:last-child{border-bottom:0}.settings-row-inset{background:#1b2f3691;padding-left:49px}
.settings-row-description{min-width:0}.settings-row-description strong{display:block;font-size:15px;line-height:1.3}.settings-row-description p{margin-top:5px;font-size:12px;color:#bdc8cb;line-height:1.45}
.settings-row-actions{display:flex;align-items:center;gap:12px;flex-shrink:0}.settings-choice-caption{font-size:12px;font-weight:800;color:#92e7af}.settings-choice-caption.off{color:#aeb9bd}
.settings-switch{width:53px;height:29px;border:1px solid #6e8a8b;border-radius:999px;flex-shrink:0;position:relative;background:#243238;cursor:pointer;transition:background .2s,border-color .2s}
.settings-switch>span{display:block;position:absolute;top:3px;left:3px;width:21px;height:21px;border-radius:50%;background:#bdc5c3;box-shadow:0 2px 5px #0b141890;transition:transform .2s,background .2s}
.settings-switch.enabled{background:#285944;border-color:#87d3a3}.settings-switch.enabled>span{transform:translateX(24px);background:#9eebba}
.settings-switch:disabled{cursor:not-allowed;opacity:.65}
.settings-switch:focus-visible,.settings-select-wrap select:focus-visible{outline:2px solid #ecab73;outline-offset:3px}
.settings-select-wrap{display:block;position:relative;flex:0 0 167px;max-width:100%}
.settings-select-wrap select{appearance:none;width:100%;padding:12px 27px 12px 12px;background:#1c2d34;color:#f5eee7;border:1px solid #778487;border-radius:9px;font:inherit;font-size:13px;font-weight:700;cursor:pointer}
.settings-select-chevron{position:absolute;right:13px;top:44%;transform:translateY(-50%);color:#e9a56d;font-size:22px;pointer-events:none}
.settings-row-disabled{opacity:.5}.settings-select-wrap select:disabled{cursor:not-allowed}
.settings-agent-visual{display:flex;gap:13px;align-items:center;margin:23px 24px 4px;padding:20px 18px;border:1px solid #648376;background:linear-gradient(110deg,#2451438f,#293b40);border-radius:13px}
.settings-agent-pulse{width:13px;height:13px}.settings-agent-visual>div{min-width:0;flex:1}.settings-agent-visual strong,.settings-agent-visual small{display:block}.settings-agent-visual strong{font-size:14px}.settings-agent-visual small{font-size:12px;color:#a5d5b7;margin-top:5px}
.settings-agent-delay{margin-top:9px}
.settings-host-row{min-height:0;border-bottom:0}


.settings-language-row{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:24px 23px 17px}
.settings-language-row>div:first-child{min-width:0}
.settings-language-row strong{font-size:15px}.settings-language-row p{font-size:12px;color:#c5cecf;line-height:1.5;margin-top:6px}
.settings-language-options{display:flex;align-items:center;gap:5px;flex-shrink:0;padding:5px;border:1px solid #586d71;background:#1a2b31;border-radius:11px}
.settings-language-options button{border:1px solid transparent;border-radius:7px;padding:10px 13px;background:transparent;color:#bdc9ca;font-size:13px;font-weight:750;white-space:nowrap}
.settings-language-options button:hover{background:#34464b}
.settings-language-options button.active{border-color:#b68460;background:linear-gradient(120deg,#795642,#594941);color:#fff3e6}
.settings-language-options button:focus-visible{outline:2px solid #f0b183;outline-offset:2px}
.settings-language-foot{display:block;padding:0 23px 21px;color:#b8c6c8;font-size:11px}
@media(max-width:1350px){.settings-panel-heading{padding:19px 20px}.settings-row{padding:17px 19px}.settings-row-inset{padding-left:30px}}
@media(max-width:1120px){.settings-columns{grid-template-columns:1fr}}
@media(max-width:900px){.settings-page{display:block}.settings-intro{margin:12px 0 25px}.settings-content-scroll{overflow:visible;padding:0 0 30px}.settings-scope{min-width:0}.settings-columns{grid-template-columns:1fr}}
@media(min-width:901px) and (max-height:720px){.settings-page{display:block}.settings-content-scroll{overflow:visible}}
@media(max-width:650px){.settings-intro{display:block}.settings-intro h1{font-size:49px}.settings-intro p{font-size:15px}.settings-scope{margin-top:20px}.settings-section-title h2{font-size:21px}.settings-row{align-items:flex-start;flex-direction:column;gap:11px;min-height:0}.settings-row-actions{align-self:flex-end}.settings-select-wrap{flex-basis:auto;width:100%}.settings-agent-visual{margin:14px 15px 2px}}
@media(max-width:650px){.settings-intro h1{font-size:44px}}
@media(max-width:650px){.settings-language-row{flex-direction:column;align-items:stretch}.settings-language-options{width:100%}.settings-language-options button{flex:1}}

.apt-settings-footer{padding:18px 25px;border-top:1px solid #617277}
.apt-settings-footer p{font-size:13px;line-height:1.5;margin:0 0 12px}
.apt-settings-warning{color:#ffb574;font-weight:700}
.apt-settings-success{color:#a7e7bd;font-weight:700}
.apt-settings-error{color:#ffb6a7;font-weight:700}
.apt-settings-actions{display:flex;justify-content:flex-end;gap:12px;flex-wrap:wrap}
.apt-settings-actions button{padding:11px 18px;border-radius:9px;font:inherit;font-weight:750;cursor:pointer}
.apt-settings-cancel{border:1px solid #778487;background:#293b43;color:#f5eee7}
.apt-settings-save{border:1px solid #e4b183;background:linear-gradient(#edb580,#d28d55);color:#15242b}
.apt-settings-actions button:disabled{opacity:.45;cursor:not-allowed}
.apt-settings-actions button:focus-visible{outline:2px solid #ecab73;outline-offset:3px}

/* G1.4 - Finition des commandes. */
.settings-language-options button.active{background:var(--hma-copper-face);border-color:var(--hma-copper-edge);color:var(--hma-copper-text);box-shadow:var(--hma-copper-shadow)}
.apt-settings-save{background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
.apt-settings-cancel{background:var(--hma-secondary-face);border-color:var(--hma-secondary-edge);color:var(--hma-secondary-text);box-shadow:var(--hma-secondary-shadow)}
.settings-language-options button.active:hover:not(:disabled),.apt-settings-save:hover:not(:disabled),.apt-settings-cancel:hover:not(:disabled){filter:brightness(1.09)}
</style>
