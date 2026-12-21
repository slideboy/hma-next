<script setup>
import { computed } from 'vue'
import SectionHeading from './SectionHeading.vue'
import { t } from './i18n.js'
import { machineLabel, managerHostFirst } from './machinePresentation.js'
import ManagerHostMark from './ManagerHostMark.vue'
import AgentUpgradeNotice from './AgentUpgradeNotice.vue'

const props = defineProps({
  machines: { type: Array, required: true },
  connectedCount: { type: Number, required: true },
  updateCount: { type: [Number, String], required: true },
})
const emit = defineEmits(['select-machine', 'show-all'])
const displayedMachines = computed(() => managerHostFirst(props.machines).slice(0, 6))
const activeMaintenanceCount = computed(() => props.machines.filter(item => item.maintenanceActivity).length)
</script>

<template>
  <section class="overview-page" aria-labelledby="overview-title">
    <header class="overview-intro">
      <h1 id="overview-title">{{ t('overview.title') }}</h1>
      <p>{{ t('overview.subtitle') }}</p>
    </header>

    <button v-if="activeMaintenanceCount" class="overview-activity-link" type="button" @click="emit('show-all')">
      <span class="overview-activity-dot" aria-hidden="true"></span>
      {{ t(activeMaintenanceCount === 1 ? 'activity.countOne' : 'activity.countMany', { count: activeMaintenanceCount }) }}
      <span aria-hidden="true">→</span>
    </button>

    <div class="overview-metrics" :aria-label="t('overview.summaryAria')">
      <div class="overview-metric">
        <strong>{{ machines.length }}</strong>
        <span>{{ t(machines.length === 1 ? 'overview.monitoredOne' : 'overview.monitored') }}</span>
      </div>
      <div class="overview-metric">
        <strong>{{ connectedCount }}</strong>
        <span>{{ t(connectedCount === 1 ? 'overview.agentsConnectedOne' : 'overview.agentsConnected') }}</span>
      </div>
      <div class="overview-metric">
        <strong>{{ updateCount }}</strong>
        <span>{{ t(updateCount === 1 ? 'overview.updatesAvailableOne' : 'overview.updatesAvailable') }}</span>
      </div>
    </div>

    <SectionHeading :title="t('overview.yourMachines')" :aside="machines.length ? t('overview.selectMachine') : ''" />

    <div v-if="!machines.length" class="glass overview-empty" role="status">
      <strong>{{ t('overview.emptyTitle') }}</strong>
      <p>{{ t('overview.emptyDescription') }}</p>
    </div>

    <div v-else class="overview-grid">
      <button
        v-for="item in displayedMachines"
        :key="item.id"
        type="button"
        class="glass overview-machine"
        :aria-label="t('overview.openAria', { name: machineLabel(item), status: t(item.pendingAgent ? 'machines.awaitingAgent' : item.connected ? 'common.connected' : 'common.offline') }) + (item.managerHost ? ' — ' + t('machines.managerHost') : '')"
        @click="emit('select-machine', item)"
      >
        <div class="overview-machine-top">
          <svg class="overview-server-icon" viewBox="0 0 28 28" aria-hidden="true">
            <rect x="5" y="4" width="18" height="8" rx="2" />
            <rect x="5" y="16" width="18" height="8" rx="2" />
            <path d="M9 8h.1M9 20h.1" stroke-width="3" />
          </svg>
          <span class="status-inline" :class="{ offline: !item.connected }">
            <span class="green-dot"></span>{{ t(item.pendingAgent ? 'machines.awaitingAgent' : item.connected ? 'common.connected' : 'common.offline') }}
          </span>
        </div>

        <div class="overview-machine-name">
          <h3>{{ machineLabel(item) }}</h3>
          <ManagerHostMark v-if="item.managerHost" class="overview-host-mark" />
          <p>{{ item.os || t('machines.distributionPending') }}</p>
        </div>

        <AgentUpgradeNotice
          v-if="item.agentUpgradeVersion"
          :version="item.agentUpgradeVersion"
          class="overview-agent-upgrade"
        />

        <div class="overview-machine-bottom">
          <div><strong>{{ item.updates ?? '—' }}</strong><small>{{ item.updates === 1 ? t('common.updatesOne') : t('common.updates') }}</small></div>
          <div><strong>{{ item.security ?? '—' }}</strong><small>{{ t('common.security') }}</small></div>
          <span class="overview-machine-arrow" aria-hidden="true">↗</span>
        </div>
      </button>
    </div>

    <button v-if="machines.length > 6" class="overview-all-link" type="button" @click="emit('show-all')">
      {{ t('overview.viewAll') }} <span aria-hidden="true">→</span>
    </button>
  </section>
</template>

<style scoped>
.overview-activity-link{display:inline-flex;align-items:center;gap:9px;max-width:100%;margin:0 0 16px;padding:7px 12px;border:1px solid #bb8b63;border-radius:20px;background:#563b2d;color:#fff4e8;font-size:12px;font-weight:800;text-align:left;box-shadow:inset 0 1px 0 #e7ae7e66}
.overview-activity-link:hover{border-color:#e1b18b;background:#684932}
.overview-activity-dot{width:7px;height:7px;border-radius:50%;background:#f4bd86;flex:0 0 auto}
.overview-intro{margin:13px 0 24px}
.overview-intro h1{font-size:var(--hma-page-title-size);line-height:1.12;color:#fff9f3}
.overview-intro p{margin-top:10px;font-size:var(--hma-page-subtitle-size);color:#c9d1d1}
.overview-metrics{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));padding:16px 0;border-top:1px solid #607278;border-bottom:1px solid #607278;margin-bottom:24px}
.overview-metric{display:flex;align-items:center;gap:18px;padding:0 23px;border-right:1px solid #61747a;min-width:0}
.overview-metric:first-child{padding-left:0}
.overview-metric:last-child{border:0}
.overview-metric strong{font-family:Georgia,"Times New Roman",serif;font-size:47px;line-height:1;color:#eaa775;text-shadow:0 2px 2px #080f13b0}
.overview-metric span{font-size:14px;color:#d6dddd}
.overview-page :deep(.section-heading){margin:24px 0 18px}
.overview-page :deep(.section-heading h2){font-family:"HMA Sans","Segoe UI",sans-serif;font-size:30px;font-weight:800;color:#fff9f4}
.overview-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:17px}
.overview-empty{padding:45px 28px;text-align:center}
.overview-empty strong{font-size:20px;color:#fff9f3}
.overview-empty p{font-size:14px;color:#c4d0d1;margin-top:12px;line-height:1.5}
.overview-machine{min-height:186px;padding:21px 24px 18px;text-align:left;color:inherit;display:flex;flex-direction:column;gap:0;transition:transform .17s ease,box-shadow .17s ease,border-color .17s ease;position:relative;overflow:hidden}
.overview-machine::before{content:"";position:absolute;inset:0;background:linear-gradient(215deg,#e7f3ef15,transparent 52%);pointer-events:none}
.overview-machine:hover{transform:translateY(-3px);border-color:#d1a27d;box-shadow:0 18px 29px #02080c79,inset 0 1px 0 #e4efec55}
.overview-machine:focus-visible{outline:3px solid #f4b376;outline-offset:3px}
.overview-machine-top{display:flex;justify-content:space-between;align-items:center;gap:12px}
.overview-server-icon{width:26px;height:26px;fill:none;stroke:#eeb27e;stroke-width:1.7;stroke-linecap:round;stroke-linejoin:round;flex:0 0 auto}
.overview-machine-name{margin-top:20px;min-width:0}
.overview-machine-name h3{font-size:20px;font-weight:800;color:#fff9f3;overflow-wrap:anywhere;line-height:1.2}
.overview-host-mark{margin-top:5px}
.overview-machine-name p{font-size:12px;color:#bdc8ca;margin-top:6px}
.overview-agent-upgrade{margin-top:9px}
.overview-machine-bottom{display:flex;align-items:flex-end;gap:27px;margin-top:auto;padding-top:16px}
.overview-machine-bottom>div{display:flex;flex-direction:column;gap:3px}
.overview-machine-bottom strong{font-size:25px;line-height:1.1;color:#fff9f3;font-weight:800}
.overview-machine-bottom small{font-size:11px;color:#c2cbcc}
.overview-machine-arrow{margin-left:auto;color:#eda877;font-size:27px;line-height:1;transition:transform .17s ease}
.overview-machine:hover .overview-machine-arrow{transform:translate(3px,-3px)}
.overview-all-link{display:block;margin:21px auto 0;padding:11px 21px;border:1px solid #9e795e;border-radius:10px;background:#26373ddd;color:#f0b689;font-size:14px;font-weight:800;box-shadow:0 7px 13px #07101466;transition:background .18s ease,border-color .18s ease}
.overview-all-link:hover{background:#3d4d51;border-color:#e3a779}
.overview-all-link span{font-size:21px;margin-left:9px}
@media(max-width:1280px){.overview-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.overview-metric{gap:11px;padding:0 12px}.overview-metric strong{font-size:39px}.overview-metric span{font-size:12px}}
@media(max-width:730px){.overview-intro{margin:17px 0 25px}.overview-intro p{font-size:15px}.overview-metrics{grid-template-columns:1fr;gap:0;padding:4px 0}.overview-metric{border:0;border-bottom:1px solid #52646a;padding:10px 4px}.overview-metric:last-child{border:0}.overview-grid{grid-template-columns:1fr}.overview-page :deep(.section-heading h2){font-size:23px}.overview-machine{min-height:175px}}

/* G1.4 - Finition des commandes. */
.overview-all-link{background:var(--hma-secondary-face);border-color:var(--hma-secondary-edge);color:var(--hma-secondary-text);box-shadow:var(--hma-secondary-shadow)}
.overview-all-link:hover:not(:disabled){filter:brightness(1.09)}
</style>
