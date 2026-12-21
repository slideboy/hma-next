<script setup>
import { computed, ref } from 'vue'
import { t } from './i18n.js'
import { machineLabel, maintenanceOverview, rebootNeeded } from './machinePresentation.js'
import ManagerHostMark from './ManagerHostMark.vue'

const props = defineProps({ machines: { type: Array, required: true } })
const emit = defineEmits(['open-maintenance'])

const activeView = ref('pending')
const scrollBody = ref(null)

const overview = computed(() => maintenanceOverview(props.machines))
const pendingMachines = computed(() => overview.value.pending)
const currentMachines = computed(() => overview.value.current)
const unavailableMachines = computed(() => overview.value.unavailable)
const updateTotal = computed(() => overview.value.updateTotal)
const securityTotal = computed(() => overview.value.securityTotal)

function categoryKey(item) {
  if (rebootNeeded(item)) {
    return item.rebootRequired === true
      ? 'detail.rebootRequired' : 'maintenance.rebootRecommended'
  }
  return item.security == null ? 'maintenance.updatesAvailable'
    : item.security > 0 ? 'maintenance.securityAffected'
    : 'maintenance.systemUpdates'
}

function selectView(value) {
  activeView.value = value
  scrollBody.value?.scrollTo({ top: 0, behavior: 'auto' })
}
</script>

<template>
  <section class="maintenance-overview" aria-labelledby="maintenance-overview-title">
    <div class="page-kicker"><span aria-hidden="true"></span>{{ t('maintenance.kicker') }}</div>
    <header class="maintenance-head">
      <h1 id="maintenance-overview-title">{{ t('maintenance.title') }}</h1>
      <p>{{ t('maintenance.subtitle') }}</p>
    </header>

    <div class="maintenance-summary glass" :aria-label="t('maintenance.summaryAria')">
      <span class="summary-accent" aria-hidden="true"></span>
      <div class="summary-primary">
        <span>{{ updateTotal === 1 ? t('maintenance.updatesAvailableOne') : t('maintenance.updatesAvailable') }}</span>
        <strong>{{ updateTotal }}</strong>
      </div>
      <div class="summary-measure">
        <strong>{{ securityTotal }}</strong>
        <span>{{ t('maintenance.security') }}</span>
      </div>
      <div class="summary-measure">
        <strong>{{ pendingMachines.length }}</strong>
        <span>{{ pendingMachines.length === 1 ? t('maintenance.concernedOne') : t('maintenance.concerned') }}</span>
      </div>
    </div>

    <div class="maintenance-tabs" role="group" :aria-label="t('maintenance.tabsAria')">
      <button type="button" :class="{ active: activeView === 'pending' }" :aria-pressed="activeView === 'pending'" @click="selectView('pending')">
        <span class="tab-label"><i class="tab-indicator is-pending"></i> {{ t('maintenance.pending') }}</span><strong>{{ pendingMachines.length }}</strong>
      </button>
      <button type="button" :class="{ active: activeView === 'current' }" :aria-pressed="activeView === 'current'" @click="selectView('current')">
        <span class="tab-label"><i class="tab-indicator is-current"></i> {{ t('maintenance.current') }}</span><strong>{{ currentMachines.length }}</strong>
      </button>
      <button type="button" :class="{ active: activeView === 'unavailable' }" :aria-pressed="activeView === 'unavailable'" @click="selectView('unavailable')">
        <span class="tab-label"><i class="tab-indicator is-unavailable"></i> {{ t('maintenance.unavailable') }}</span><strong>{{ unavailableMachines.length }}</strong>
      </button>
    </div>

    <div ref="scrollBody" class="maintenance-list-scroll">
      <div v-if="!machines.length" class="maintenance-empty" role="status">
        <strong>{{ t('maintenance.emptyFleet') }}</strong>
        <p>{{ t('maintenance.emptyDescription') }}</p>
      </div>
      <template v-else-if="activeView === 'pending'">
        <div class="list-context"><h2>{{ t('maintenance.toHandle') }}</h2><span>{{ pendingMachines.length === 1 ? t('maintenance.interventionsCountOne', { count: pendingMachines.length }) : t('maintenance.interventionsCount', { count: pendingMachines.length }) }}</span></div>
        <div v-if="pendingMachines.length" class="maintenance-worklist">
          <button
            v-for="(item, index) in pendingMachines"
            :key="item.id"
            class="maintenance-workitem"
            type="button"
            :aria-label="t('maintenance.openAria', { name: machineLabel(item) }) + (item.managerHost ? ' — ' + t('machines.managerHost') : '')"
            @click="emit('open-maintenance', item)"
          >
            <span class="workitem-index">{{ String(index + 1).padStart(2, '0') }}</span>
            <span class="workitem-identity"><strong>{{ machineLabel(item) }}</strong><ManagerHostMark v-if="item.managerHost" /><small>{{ item.os || t('machines.distributionPending') }}</small></span>
            <span class="workitem-category" :class="{ 'has-security': item.security > 0, 'has-reboot': rebootNeeded(item) }"><i></i>{{ t(categoryKey(item)) }}</span>
            <span class="workitem-quantity"><strong>{{ item.updates ?? '—' }}</strong><small>{{ item.updates === 1 ? t('maintenance.updatesSmallOne') : t('maintenance.updatesSmall') }}</small></span>
            <span class="workitem-security"><strong>{{ item.security ?? '—' }}</strong><small>{{ t('maintenance.securitySmall') }}</small></span>
            <span class="workitem-action">{{ t('maintenance.open') }} <span aria-hidden="true">↗</span></span>
          </button>
        </div>
        <p v-else class="maintenance-empty">{{ t('maintenance.noUpdates') }}</p>
      </template>

      <template v-else-if="activeView === 'current'">
        <div class="list-context"><h2>{{ t('maintenance.currentMachines') }}</h2><span>{{ currentMachines.length === 1 ? t('maintenance.noPendingOne', { count: currentMachines.length }) : t('maintenance.noPending', { count: currentMachines.length }) }}</span></div>
        <div v-if="currentMachines.length" class="state-worklist">
          <button v-for="item in currentMachines" :key="item.id" type="button" class="state-workitem" :aria-label="t('maintenance.openAria', { name: machineLabel(item) }) + (item.managerHost ? ' — ' + t('machines.managerHost') : '')" @click="emit('open-maintenance', item)">
            <span class="state-emblem is-current">✓</span>
            <span class="state-name"><strong>{{ machineLabel(item) }}</strong><ManagerHostMark v-if="item.managerHost" /><small>{{ item.os || t('machines.distributionPending') }}</small></span>
            <span class="state-description">{{ t('maintenance.currentRow') }}</span>
            <span class="state-action">{{ t('maintenance.open') }} <span aria-hidden="true">↗</span></span>
          </button>
        </div>
        <p v-else class="maintenance-empty">{{ t('maintenance.noneCategory') }}</p>
      </template>

      <template v-else>
        <div class="list-context"><h2>{{ t('maintenance.toCheck') }}</h2><span>{{ unavailableMachines.length === 1 ? t('maintenance.statusCountOne', { count: unavailableMachines.length }) : t('maintenance.statusCount', { count: unavailableMachines.length }) }}</span></div>
        <div v-if="unavailableMachines.length" class="state-worklist">
          <button v-for="item in unavailableMachines" :key="item.id" type="button" class="state-workitem" :aria-label="t('maintenance.openAria', { name: machineLabel(item) }) + (item.managerHost ? ' — ' + t('machines.managerHost') : '')" @click="emit('open-maintenance', item)">
            <span class="state-emblem is-unavailable">!</span>
            <span class="state-name"><strong>{{ machineLabel(item) }}</strong><ManagerHostMark v-if="item.managerHost" /><small>{{ item.os || t('machines.distributionPending') }}</small></span>
            <span class="state-description">{{ t(item.pendingAgent ? 'machines.awaitingAgent' : !item.connected ? 'maintenance.agentOfflineUnknown' : !item.maintenanceSupported ? 'maintenance.unsupported' : item.maintenanceStatus === 'error' ? 'maintenance.collectionFailed' : item.maintenanceStatus === 'not_collected' ? 'machineMaint.notCollected' : item.updates === 0 ? 'detail.rebootUnknown' : 'maintenance.stateUnknown') }}</span>
            <span class="state-action">{{ t('maintenance.open') }} <span aria-hidden="true">↗</span></span>
          </button>
        </div>
        <p v-else class="maintenance-empty">{{ t('maintenance.allReachable') }}</p>
      </template>
    </div>
  </section>
</template>

<style scoped>
.maintenance-overview{padding-top:5px}
.maintenance-head{margin-bottom:24px}
.maintenance-head h1{font-size:var(--hma-page-title-size);line-height:1.12;color:#fff9f3}
.maintenance-head p{font-size:var(--hma-page-subtitle-size);color:#cbd4d5;margin-top:10px}
.maintenance-summary{position:relative;display:grid;grid-template-columns:minmax(0,1.5fr) repeat(2,minmax(0,1fr));align-items:center;min-height:132px;margin-bottom:23px;overflow:hidden;background:var(--hma-panel-light),linear-gradient(110deg,#425b63e0,#30464ee5 64%,#283e47e5)}
.summary-accent{position:absolute;top:-25px;left:15px;width:11px;height:137px;background:linear-gradient(#ffd09d,#d98c56);transform:rotate(26deg);box-shadow:0 0 9px #eea66c66}
.summary-primary{display:flex;align-items:center;justify-content:center;gap:22px;padding:19px 28px 19px 38px;border-right:1px solid #748489}
.summary-primary>span{font-size:16px;line-height:1.4;color:#fff4eb;font-weight:800;max-width:145px}
.summary-primary strong{font-family:Georgia,"Times New Roman",serif;font-size:clamp(58px,4.5vw,73px);font-weight:700;line-height:1;color:#edaa76;text-shadow:0 3px 2px #503024a0}
.summary-measure{display:flex;flex-direction:column;align-items:center;justify-content:center;gap:4px;text-align:center;padding:18px 12px;min-width:0;border-right:1px solid #687d82}
.summary-measure:last-child{border-right:0}
.summary-measure strong{font-size:34px;font-weight:800;line-height:1.1;color:#fffaf4;font-variant-numeric:tabular-nums}
.summary-measure>span{font-size:12px;color:#c6d0d0}
.maintenance-tabs{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;margin-bottom:19px}
.maintenance-tabs button{display:flex;align-items:center;justify-content:space-between;gap:12px;min-height:59px;text-align:left;padding:12px 19px;border:1px solid #667d82;border-radius:11px;color:#ccd6d4;background:linear-gradient(165deg,#314950a6,#1c3038d6);font-size:15px;font-weight:800;transition:background .17s ease,border-color .17s ease}
.maintenance-tabs button:hover{border-color:#bd9475;background:#3d545a}
.maintenance-tabs button.active{background:var(--hma-copper-face);border-color:var(--hma-copper-edge);color:var(--hma-copper-text);box-shadow:var(--hma-copper-shadow)}
.maintenance-tabs button.active:hover:not(:disabled){border-color:var(--hma-selected-hover-edge);box-shadow:var(--hma-selected-hover-shadow)}
.maintenance-tabs button>strong{font-size:25px;line-height:1;color:#eeb282;min-width:24px;text-align:center}
.maintenance-tabs button.active>strong{color:#fff8ef}
.tab-label{display:flex;align-items:center;gap:11px;white-space:nowrap}
.tab-indicator{width:9px;height:9px;border-radius:50%;display:inline-block;flex:0 0 9px}
.tab-indicator.is-pending{background:#eda875;box-shadow:0 0 7px #e7a16c66}
.tab-indicator.is-current{background:#8de0aa;box-shadow:0 0 7px #88e1ab66}
.tab-indicator.is-unavailable{background:#d8a090;box-shadow:0 0 7px #c8857559}
.maintenance-list-scroll{min-width:0;padding:3px 5px 12px 2px}
.list-context{display:flex;align-items:center;gap:16px;margin-bottom:16px;min-width:0}
.list-context::before{content:"";width:43px;height:3px;background:#eba773;flex:0 0 43px}
.list-context h2{font-size:24px;font-weight:800;color:#fffaf4;white-space:nowrap}
.list-context>span{margin-left:auto;color:#b9c8c9;font-size:12px;white-space:nowrap}
.maintenance-worklist,.state-worklist{display:grid;gap:11px}
.maintenance-workitem,.state-workitem{width:100%;text-align:left;border:1px solid #70878a;border-radius:13px;background:var(--hma-panel-light),linear-gradient(110deg,#3e565ed4,#2c424bdc 75%);box-shadow:0 8px 15px #050e1268,inset 0 1px 0 #e1efed43;color:#f3f2ed;transition:transform .17s ease,border-color .17s ease,background .17s ease;position:relative;overflow:hidden}
.maintenance-workitem:hover,.state-workitem:hover{transform:translateX(3px);border-color:#da9f72;background:var(--hma-panel-light),linear-gradient(110deg,#48616a,#354c55 75%)}
.maintenance-workitem{display:grid;grid-template-columns:35px minmax(175px,1.55fr) minmax(135px,1fr) 95px 92px 83px;align-items:center;column-gap:15px;padding:17px 21px;min-height:91px}
.maintenance-workitem::before{content:"";position:absolute;left:0;top:13px;bottom:13px;width:4px;background:#e8a26c;border-radius:0 3px 3px 0}
.workitem-index{font-family:Georgia,"Times New Roman",serif;font-size:19px;color:#e9a875}
.workitem-identity,.workitem-quantity,.workitem-security{display:flex;flex-direction:column;gap:5px;min-width:0}
.workitem-identity strong{font-size:17px;font-weight:800;color:#fffaf4;overflow-wrap:anywhere}
.workitem-identity small{font-size:11px;color:#c1cbcc}
.workitem-category{display:flex;align-items:center;gap:9px;color:#bfcacc;font-size:12px;font-weight:700}
.workitem-category i{width:8px;height:8px;border-radius:50%;background:#8ebbbd;flex:0 0 8px}
.workitem-category.has-security,.workitem-category.has-reboot{color:#f1ba91}
.workitem-category.has-security i,.workitem-category.has-reboot i{background:#e9a371;box-shadow:0 0 7px #e8a37155}
.workitem-quantity,.workitem-security{align-items:center}
.workitem-quantity strong{font-size:29px;color:#eeaa75;line-height:1;font-weight:800}
.workitem-security strong{font-size:26px;color:#fff8f2;line-height:1;font-weight:800}
.workitem-quantity small,.workitem-security small{font-size:11px;color:#c8d0d0}
.workitem-action,.state-action{justify-self:end;display:flex;align-items:center;gap:10px;color:#f0b684;font-size:12px;font-weight:800;white-space:nowrap}
.workitem-action>span,.state-action>span{font-size:22px;line-height:1}
.state-workitem{display:grid;grid-template-columns:42px minmax(140px,1.2fr) minmax(160px,1.5fr) 94px;align-items:center;gap:18px;min-height:86px;padding:18px 25px}
.state-emblem{display:grid;place-items:center;width:31px;height:31px;border-radius:50%;font-weight:800;font-size:20px;border:1px solid #89d29f;color:#a2ebba}
.state-emblem.is-unavailable{border-color:#d59b88;color:#e4af9d}
.state-name{display:flex;flex-direction:column;gap:5px;min-width:0}
.state-name strong{font-size:18px;font-weight:800;color:#fffaf4;overflow-wrap:anywhere}
.state-name small{font-size:12px;color:#bfcbcb}
.state-description{font-size:13px;color:#d0dad8}
.maintenance-empty{border:1px solid var(--hma-panel-edge);border-radius:13px;background:var(--hma-panel-light),linear-gradient(110deg,#354d55ba,#293e46ba);padding:35px;color:#cbd5d2;font-size:14px}
.maintenance-empty strong{display:block;font-size:18px;color:#fff9f3}
.maintenance-empty p{margin-top:12px;line-height:1.5}
@media(max-width:1330px){.maintenance-workitem{grid-template-columns:28px minmax(155px,1.5fr) minmax(120px,1fr) 70px 70px 30px;gap:10px;padding:16px}.workitem-action{font-size:0}.workitem-action>span{font-size:22px}}
@media(max-width:1090px){.maintenance-workitem{grid-template-columns:26px minmax(0,1fr) 66px 66px 26px;gap:10px}.workitem-index{grid-row:1/3}.workitem-identity{grid-column:2;grid-row:1}.workitem-category{grid-column:2;grid-row:2}.workitem-quantity{grid-column:3;grid-row:1/3}.workitem-security{grid-column:4;grid-row:1/3}.workitem-action{grid-column:5;grid-row:1/3}}
@media(max-width:900px){.maintenance-tabs{position:sticky;top:0;z-index:4;padding:9px 0;background:#1c2a30;box-shadow:0 9px 14px #0713198c}}
@media(max-width:680px){.maintenance-kicker{margin-bottom:14px}.maintenance-head{margin-bottom:20px}.maintenance-head h1{font-size:44px}.maintenance-head p{font-size:14px}.maintenance-summary{min-height:110px;grid-template-columns:1.2fr 1fr 1fr;margin-bottom:20px}.summary-primary{padding:16px 10px 16px 23px;gap:8px;flex-direction:column;align-items:center}.summary-primary>span{font-size:11px;text-align:center}.summary-primary strong{font-size:42px}.summary-measure{padding:10px 5px}.summary-measure strong{font-size:28px}.summary-measure>span{font-size:10px}.maintenance-tabs{gap:6px}.maintenance-tabs button{padding:12px 9px;font-size:11px;min-height:50px;gap:5px}.tab-label{gap:5px}.tab-indicator{width:6px;height:6px;flex:0 0 6px}.maintenance-tabs button>strong{font-size:19px;min-width:14px}.list-context{gap:10px}.list-context::before{width:25px;flex-basis:25px}.list-context h2{font-size:20px}.list-context>span{display:none}.maintenance-workitem{grid-template-columns:minmax(0,1fr) 51px 42px;padding:17px 12px 17px 18px;gap:9px}.workitem-index{display:none}.workitem-identity{grid-column:1;grid-row:1}.workitem-category{grid-column:1;grid-row:2}.workitem-quantity{grid-column:2;grid-row:1/3}.workitem-security{grid-column:3;grid-row:1/3}.workitem-action{display:none}.workitem-identity strong{font-size:15px}.workitem-identity small,.workitem-category{font-size:10px}.workitem-quantity strong{font-size:23px}.workitem-security strong{font-size:21px}.workitem-quantity small,.workitem-security small{font-size:9px}.state-workitem{grid-template-columns:30px minmax(0,1fr) 22px;gap:10px;padding:15px}.state-emblem{width:27px;height:27px;font-size:16px}.state-name strong{font-size:15px}.state-description{grid-column:2;grid-row:2;font-size:11px}.state-action{grid-column:3;grid-row:1/3;font-size:0}.state-action>span{font-size:20px}}
@media(max-width:680px){.maintenance-head p{font-size:15px}}
</style>
