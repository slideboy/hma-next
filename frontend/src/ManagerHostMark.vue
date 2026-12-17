<script setup>
import { t } from './i18n.js'
</script>

<template>
  <span class="manager-host-mark">
    <svg viewBox="0 0 24 24" aria-hidden="true">
      <path d="M12 22s8-4 8-11V5l-8-3-8 3v6c0 7 8 11 8 11z"/>
    </svg>
    <span>{{ t('machines.managerHost') }}</span>
  </span>
</template>

<style scoped>
.manager-host-mark{
  display:inline-flex;
  align-items:center;
  gap:5px;
  color:#e9a56e;
  font-size:12px;
  font-weight:750;
  line-height:1.35;
}
.manager-host-mark svg{
  width:14px;
  height:14px;
  flex-shrink:0;
  fill:none;
  stroke:currentColor;
  stroke-width:1.8;
  stroke-linejoin:round;
}
</style>
