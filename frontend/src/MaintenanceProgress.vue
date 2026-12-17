<script setup>
import { computed, onMounted, onBeforeUnmount, ref } from 'vue'
import { t } from './i18n.js'
import { formatOperationElapsed } from './maintenanceProgress.js'

const props = defineProps({
  requestedAt: { type: Number, default: 0 },
})

const now = ref(Date.now() / 1000)
let timer = null

const elapsed = computed(() =>
  formatOperationElapsed(props.requestedAt, now.value))

onMounted(() => {
  timer = window.setInterval(() => {
    now.value = Date.now() / 1000
  }, 1000)
})

onBeforeUnmount(() => {
  if (timer !== null) window.clearInterval(timer)
})
</script>

<template>
  <span class="maintenance-progress">
    <span class="maintenance-spinner" aria-hidden="true"></span>
    <span role="timer" aria-live="off">
      {{ t('machineMaint.progress.elapsed') }} :
      <strong>{{ elapsed }}</strong>
    </span>
  </span>
</template>

<style scoped>
.maintenance-progress{
  display:flex;
  align-items:center;
  gap:10px;
  margin:12px 0;
  color:#eab180;
  font-size:14px;
  line-height:1.5;
}
.maintenance-progress strong{
  font-variant-numeric:tabular-nums;
  font-size:16px;
  font-weight:800;
}
.maintenance-spinner{
  flex:0 0 20px;
  width:20px;
  height:20px;
  border:3px solid #66777b;
  border-top-color:#eab180;
  border-radius:50%;
  animation:maintenance-spin .9s linear infinite;
}
@keyframes maintenance-spin{
  to{transform:rotate(360deg)}
}
@media(prefers-reduced-motion:reduce){
  .maintenance-spinner{animation:none}
}
</style>
