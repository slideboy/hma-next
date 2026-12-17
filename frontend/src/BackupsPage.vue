<script setup>
import BackupSettingsPanel from './BackupSettingsPanel.vue'
import { t } from './i18n.js'

defineProps({ csrfToken: { type: String, required: true } })
const emit = defineEmits(['unauthorized', 'restore'])
</script>

<template>
  <section class="backups-page" aria-labelledby="backups-page-title">
    <header class="backups-intro">
      <h1 id="backups-page-title">{{ t('backup.title') }}</h1>
      <p>{{ t('backup.pageSubtitle') }}</p>
    </header>
    <div class="backups-content-scroll" role="region" aria-labelledby="backups-content-title" tabindex="0">
      <h2 id="backups-content-title" class="sr-only">{{ t('backup.pageSections') }}</h2>
      <BackupSettingsPanel
        :csrf-token="csrfToken"
        @unauthorized="emit('unauthorized')"
        @restore="emit('restore', $event)"
      />
    </div>
  </section>
</template>

<style scoped>
.backups-page{min-width:0;min-height:0;color:#f7f4ef}
.backups-intro{margin:4px 0 27px;flex-shrink:0}
.backups-content-scroll{min-width:0;padding:0 1px 28px}
.backups-content-scroll:focus-visible{outline:2px solid #ecab73;outline-offset:-2px}
@media(min-width:901px) and (min-height:721px){
  .backups-page{display:flex;flex-direction:column}
  .backups-content-scroll{flex:1;min-height:0;overflow-x:hidden;overflow-y:auto;overscroll-behavior-y:contain;padding:0 8px 28px 1px;scrollbar-width:thin;scrollbar-color:#a1785f #1b2b33}
  .backups-content-scroll::-webkit-scrollbar{width:9px}
  .backups-content-scroll::-webkit-scrollbar-track{background:#1b2b33}
  .backups-content-scroll::-webkit-scrollbar-thumb{background:#896b5c;border-radius:9px;border:2px solid #1b2b33}
}
.backups-intro h1{font-family:Georgia,'Times New Roman',serif;font-size:var(--hma-page-title-size);font-weight:740;letter-spacing:-.035em;line-height:1.12;margin:0 0 10px}
.backups-intro p{color:#c9d1d1;font-size:var(--hma-page-subtitle-size);line-height:1.5}
.sr-only{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
@media(max-width:900px){.backups-intro{margin:12px 0 25px}}
@media(max-width:650px){.backups-intro h1{font-size:44px}.backups-intro p{font-size:15px}}
</style>
