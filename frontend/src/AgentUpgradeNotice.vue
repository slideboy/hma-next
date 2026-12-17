<script setup>
import { t } from './i18n.js'

defineProps({
  version: { type: String, required: true },
})
</script>

<template>
  <span class="agent-upgrade-notice">
    <svg viewBox="0 0 24 24" aria-hidden="true">
      <circle cx="12" cy="12" r="9"/>
      <path d="M12 16V8m-4 4 4-4 4 4"/>
    </svg>
    <span>{{ t('agentUpgrade.available', { version }) }}</span>
  </span>
</template>

<style scoped>
.agent-upgrade-notice{
  display:inline-flex;
  align-items:center;
  gap:5px;
  color:#efb17e;
  font-size:12px;
  font-weight:700;
  line-height:1.35;
  white-space:normal;
  overflow-wrap:anywhere;
}
.agent-upgrade-notice svg{
  width:15px;
  height:15px;
  flex:0 0 15px;
  fill:none;
  stroke:currentColor;
  stroke-width:1.7;
  stroke-linecap:round;
  stroke-linejoin:round;
}
</style>
