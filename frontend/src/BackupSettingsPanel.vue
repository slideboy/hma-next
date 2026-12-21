<script setup>
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
} from 'vue'

import {
  adminBackupSettings,
  adminSaveBackupSettings,
  backupArchiveDownloadURL,
  adminRestoreStatus,
  ApiError,
} from './adminAuth.js'

import { language, t } from './i18n.js'
import { createManualBackupTracker } from './manualBackup.js'
import { createBackupHistoryTracker } from './backupHistory.js'

const props = defineProps({
  csrfToken: { type: String, required: true },
})

const emit = defineEmits(['unauthorized', 'restore'])

const settings = ref(null)
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const saved = ref(false)
const hours = Array.from({ length: 24 }, (_, i) => i)
const minutes = Array.from({ length: 60 }, (_, i) => i)
const twoDigits = value => String(value).padStart(2, '0')

let sessionLost = false

const valid = computed(() => {
  const s = settings.value

  return s &&
    Number.isInteger(s.hour) &&
    s.hour >= 0 && s.hour <= 23 &&
    Number.isInteger(s.minute) &&
    s.minute >= 0 && s.minute <= 59
})

function unauthorized() {
  if (sessionLost) return

  sessionLost = true

  restoreReadController?.abort()
  manual.stop()
  history.stop()

  emit('unauthorized')
}

function handleError(err) {
  if (err instanceof ApiError && err.status === 401) {
    unauthorized()
  } else {
    error.value = t('backup.error')
  }
}

async function load() {
  loading.value = true
  error.value = ''

  try {
    settings.value = await adminBackupSettings()
  } catch (err) {
    handleError(err)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!valid.value || saving.value) return

  saving.value = true
  error.value = ''
  saved.value = false

  try {
    settings.value = await adminSaveBackupSettings(
      settings.value,
      props.csrfToken,
    )

    saved.value = true
  } catch (err) {
    handleError(err)
  } finally {
    saving.value = false
  }
}

const manual = createManualBackupTracker({
  onUnauthorized: unauthorized,
})

const history = createBackupHistoryTracker({
  onUnauthorized: unauthorized,
})

const {
  state: manualState,
  statusError: manualStatusError,
  requestError: manualRequestError,
  submitting: manualSubmitting,
  canStart: canStartManual,
} = manual

const {
  results,
  archives,
  resultsError,
  archivesError,
  refreshing,
} = history

const restoreState = ref(null)
const restoreStatusError = ref(false)
const restoreFileError = ref(false)
const restoreSelection = ref(null)
const restoreDialog = ref(null)
const restoreFileInput = ref(null)

let restoreReadController = null

const restoreAllowed = computed(() =>
  canStartManual.value &&
  !saving.value &&
  restoreState.value !== null &&
  !['queued', 'unknown'].includes(restoreState.value) &&
  !restoreStatusError.value,
)

async function loadRestoreStatus() {
  if (restoreReadController) return

  const controller = new AbortController()
  restoreReadController = controller

  try {
    const status = await adminRestoreStatus(controller.signal)

    if (!controller.signal.aborted) {
      restoreState.value = status
      restoreStatusError.value = false
    }
  } catch (err) {
    if (controller.signal.aborted) return

    if (err instanceof ApiError && err.status === 401) {
      unauthorized()
    } else {
      restoreStatusError.value = true
    }
  } finally {
    if (restoreReadController === controller) {
      restoreReadController = null
    }
  }
}

function refreshBackupHistory() {
  void history.refresh()
  void loadRestoreStatus()
}

function selectRestoreArchive(archive) {
  if (!restoreAllowed.value) return

  restoreFileError.value = false
  restoreSelection.value = {
    name: archive.name,
    source: archive.name,
    date: archive.modified_at,
  }

  restoreDialog.value?.showModal()
}

function selectRestoreFile(event) {
  const file = event.target.files?.[0]
  event.target.value = ''

  if (!file || !restoreAllowed.value) return

  restoreFileError.value = !file.name.toLowerCase().endsWith('.tar.gz') ||
    file.size === 0

  if (restoreFileError.value) return

  restoreSelection.value = {
    name: file.name,
    source: file,
  }

  restoreDialog.value?.showModal()
}

function confirmRestore() {
  if (!restoreAllowed.value || !restoreSelection.value) return

  const source = restoreSelection.value.source

  restoreDialog.value?.close()
  emit('restore', source)
}

const automaticResult = computed(
  () => results.value?.automatic ?? null,
)

// The existing manual endpoint reports live activity.
// Persistent results also include interrupted operations.
const manualResult = computed(() => {
  const current = manualState.value

  if (
    !manualStatusError.value &&
    current &&
    current.status !== 'idle'
  ) {
    return current
  }

  return results.value?.manual ?? null
})

const automaticCount = computed(() =>
  archives.value?.filter(
    entry => entry.type === 'automatic',
  ).length ?? 0,
)

const manualCount = computed(() =>
  archives.value?.filter(
    entry => entry.type === 'manual',
  ).length ?? 0,
)

const locale = computed(() =>
  language.value === 'fr' ? 'fr-FR' : 'en-GB',
)

function formatDate(value) {
  if (!value) return ''

  return new Intl.DateTimeFormat(
    locale.value,
    { dateStyle: 'short', timeStyle: 'medium' },
  ).format(new Date(value))
}

function resultDate(result) {
  return result?.finished_at ||
    result?.started_at ||
    ''
}

function resultClass(result) {
  switch (result?.status) {
    case 'success':
      return 'backup-success'
    case 'failed':
      return 'backup-error'
    case 'running':
    case 'interrupted':
      return 'backup-busy'
    default:
      return 'backup-hint'
  }
}

function formatSize(bytes) {
  const units = ['bytes', 'kib', 'mib', 'gib', 'tib']

  let value = bytes
  let unit = 0

  while (
    value >= 1024 &&
    unit < units.length - 1
  ) {
    value /= 1024
    unit++
  }

  const formatted = new Intl.NumberFormat(
    locale.value,
    { maximumFractionDigits: unit === 0 ? 0 : 1 },
  ).format(value)

  return formatted + ' ' + t(`backup.unit.${units[unit]}`)
}

async function startManual() {
  await manual.start(props.csrfToken)

  if (!sessionLost) {
    await history.refresh()
  }
}

onMounted(() => {
  load()
  manual.mount()
  history.mount()
  void loadRestoreStatus()
})

onBeforeUnmount(() => {
  restoreReadController?.abort()
  manual.stop()
  history.stop()
})
</script>

<template>
  <div class="backup-panel">

    <section class="backup-section backup-automatic" aria-labelledby="backup-automatic-title">
      <h3 id="backup-automatic-title" class="backup-subtitle">
        {{ t('backup.automaticTitle') }}
      </h3>
      <div class="backup-card">

        <p class="backup-description">
          {{ t('backup.description') }}
        </p>

        <p v-if="loading" role="status">
          {{ t('backup.loading') }}
        </p>

        <template v-else-if="settings">
          <label class="backup-toggle">
            <input
              v-model="settings.enabled"
              type="checkbox"
              :disabled="saving"
              @change="saved = false"
            />
            <span>{{ t('backup.enabled') }}</span>
          </label>

          <div class="backup-schedule">
            <div class="backup-fields">
              <label>
                <span>{{ t('backup.hour') }}</span>
                <select
                  v-model.number="settings.hour"
                  :disabled="saving"
                  @change="saved = false"
                >
                  <option v-for="value in hours" :key="value" :value="value">{{ twoDigits(value) }}</option>
                </select>
              </label>

              <label>
                <span>{{ t('backup.minute') }}</span>
                <select
                  v-model.number="settings.minute"
                  :disabled="saving"
                  @change="saved = false"
                >
                  <option v-for="value in minutes" :key="value" :value="value">{{ twoDigits(value) }}</option>
                </select>
              </label>
            </div>

            <button
              type="button"
              class="backup-save"
              :disabled="!valid || saving"
              @click="save"
            >
              {{ t(saving ? 'backup.saving' : 'backup.save') }}
            </button>
          </div>

          <p class="backup-hint">{{ t('backup.timezone', { timezone: settings.timezone }) }}</p>

          <p v-if="saved" role="status" class="backup-success">
            {{ t('backup.saved') }}
          </p>
        </template>

        <button
          v-if="!loading && !settings"
          type="button"
          class="backup-save"
          @click="load"
        >
          {{ t('backup.retry') }}
        </button>

        <p v-if="error" role="alert" class="backup-error">
          {{ error }}
        </p>

        <div class="backup-result" aria-live="polite">
          <h4 class="backup-result-label">
            {{ t('backup.automaticLastResult') }}
          </h4>

          <div v-if="automaticResult" class="backup-result-line">
            <span :class="resultClass(automaticResult)">
              {{ t(`backup.result.${automaticResult.status}`) }}
            </span>

            <time
              v-if="resultDate(automaticResult)"
              :datetime="resultDate(automaticResult)"
              class="backup-result-date"
            >
              {{ formatDate(resultDate(automaticResult)) }}
            </time>
          </div>

          <p v-else class="backup-hint">
            {{ t(resultsError
              ? 'backup.resultsUnavailable'
              : 'backup.manualLoading') }}
          </p>
        </div>
      </div>
    </section>

    <section
      class="backup-section backup-manual"
      aria-labelledby="backup-manual-title"
    >
      <h3 id="backup-manual-title" class="backup-subtitle">
        {{ t('backup.manualTitle') }}
      </h3>
      <div class="backup-card">

        <p class="backup-description">
          {{ t('backup.manualDescription') }}
        </p>

        <button
          type="button"
          class="backup-save backup-manual-button"
          :disabled="!canStartManual"
          @click="startManual"
        >
          {{ t(manualSubmitting
            ? 'backup.manualSending'
            : !manualStatusError && manualState?.status === 'running'
              ? 'backup.manualRunning'
              : 'backup.manualStart') }}
        </button>

        <div class="backup-manual-status" aria-live="polite">
          <p
            v-if="manualStatusError"
            role="alert"
            class="backup-error"
          >
            {{ t('backup.manualStatusError') }}
          </p>

          <p
            v-else-if="manualState?.active_type === 'automatic'"
            role="status"
            class="backup-busy"
          >
            {{ t('backup.manualAutomaticBusy') }}
          </p>

          <div class="backup-result backup-manual-result">
            <h4 class="backup-result-label">
              {{ t('backup.manualLastResult') }}
            </h4>

            <div v-if="manualResult" class="backup-result-line">
              <span :class="resultClass(manualResult)">
                {{ t(`backup.result.${manualResult.status}`) }}
              </span>

              <time
                v-if="resultDate(manualResult)"
                :datetime="resultDate(manualResult)"
                class="backup-result-date"
              >
                {{ formatDate(resultDate(manualResult)) }}
              </time>
            </div>

            <p v-else class="backup-hint">
              {{ t(resultsError
                ? 'backup.resultsUnavailable'
                : 'backup.manualLoading') }}
            </p>
          </div>

          <div
            v-if="manualRequestError"
            class="backup-manual-request"
          >
            <h4 class="backup-result-label">
              {{ t('backup.manualLastRequest') }}
            </h4>

            <p role="alert" class="backup-error">
              {{ t(manualRequestError) }}
            </p>
          </div>
        </div>
      </div>
    </section>

    <p
      v-if="resultsError"
      role="alert"
      class="backup-busy"
    >
      {{ t('backup.resultsRefreshError') }}
    </p>

    <p
      v-if="results && !results.metadata_ok"
      role="alert"
      class="backup-busy"
    >
      {{ t('backup.metadataWarning') }}
    </p>

    <section
      class="backup-section backup-history"
      aria-labelledby="backup-history-title"
    >
      <h3 id="backup-history-title" class="backup-subtitle">
        {{ t('backup.historyTitle') }}
      </h3>
      <div class="backup-card">

        <div class="backup-history-toolbar">
          <div v-if="archives !== null" class="backup-counts">
            <span>
              {{ t('backup.automaticCount', {
                count: automaticCount,
              }) }}
            </span>

            <span>
              {{ t('backup.manualCount', {
                count: manualCount,
              }) }}
            </span>
          </div>

          <button
            type="button"
            class="backup-icon-button"
            :disabled="refreshing"
            :title="t('backup.refreshHistory')"
            :aria-label="t('backup.refreshHistory')"
            @click="refreshBackupHistory"
          >
            <svg
              viewBox="0 0 24 24"
              width="18"
              height="18"
              fill="none"
              stroke="currentColor"
              stroke-width="1.7"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M20 7v5h-5"/>
              <path d="M4 17v-5h5"/>
              <path d="M20 12a8 8 0 0 0-13.7-5.7L4 9"/>
              <path d="M4 12a8 8 0 0 0 13.7 5.7L20 15"/>
            </svg>
          </button>
        </div>

        <p
          v-if="archivesError"
          role="alert"
          class="backup-error"
        >
          {{ t('backup.historyRefreshError') }}
        </p>

        <p
          v-if="archives === null && !archivesError"
          role="status"
          class="backup-hint"
        >
          {{ t('backup.historyLoading') }}
        </p>

        <p
          v-else-if="archives !== null && archives.length === 0"
          class="backup-hint"
        >
          {{ t('backup.historyEmpty') }}
        </p>

        <template v-else-if="archives !== null">
          <div
            class="backup-history-scroll"
            role="region"
            aria-labelledby="backup-history-title"
            tabindex="0"
          >
            <table class="backup-history-table">
              <thead>
                <tr>
                  <th scope="col">{{ t('backup.archiveDate') }}</th>
                  <th scope="col">{{ t('backup.archiveType') }}</th>
                  <th scope="col" class="backup-size">
                    {{ t('backup.archiveSize') }}
                  </th>
                  <th scope="col" class="backup-action">
                    {{ t('backup.archiveAction') }}
                  </th>
                </tr>
              </thead>

              <tbody>
                <tr
                  v-for="archive in archives"
                  :key="archive.name"
                >
                  <td>
                    <time :datetime="archive.modified_at">
                      {{ formatDate(archive.modified_at) }}
                    </time>
                  </td>

                  <td>
                    {{ t(`backup.type.${archive.type}`) }}
                  </td>

                  <td class="backup-size">
                    {{ formatSize(archive.size) }}
                  </td>

                  <td class="backup-action">
                    <a
                      class="backup-icon-button"
                      :href="backupArchiveDownloadURL(archive.name)"
                      :download="archive.name"
                      :title="t('backup.downloadArchive')"
                      :aria-label="t('backup.downloadNamedArchive', {
                        name: archive.name,
                      })"
                    >
                      <svg
                        viewBox="0 0 24 24"
                        width="18"
                        height="18"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="1.7"
                        stroke-linecap="round"
                        stroke-linejoin="round"
                        aria-hidden="true"
                      >
                        <path d="M12 3v12"/>
                        <path d="m7 10 5 5 5-5"/>
                        <path d="M4 16v5h16v-5"/>
                      </svg>
                    </a>

                    <button
                      type="button"
                      class="backup-icon-button"
                      :disabled="!restoreAllowed"
                      :title="t('restore.action')"
                      :aria-label="t('restore.namedAction', { name: archive.name })"
                      @click="selectRestoreArchive(archive)"
                    >
                      <svg
                        viewBox="0 0 24 24"
                        width="18"
                        height="18"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="1.7"
                        stroke-linecap="round"
                        stroke-linejoin="round"
                        aria-hidden="true"
                      >
                        <path d="M3 12a9 9 0 1 1 3 6.7"/>
                        <path d="M3 5v7h7"/>
                      </svg>
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div class="backup-history-footer">
            <span>
              {{ t('backup.archiveCount', {
                count: archives.length,
              }) }}
            </span>

          </div>
        </template>

        <p class="backup-hint backup-retention-note">
          {{ t('backup.fixedRetention') }}
        </p>

        <div class="restore-import">
          <input
            ref="restoreFileInput"
            type="file"
            accept=".tar.gz,application/gzip"
            hidden
            @change="selectRestoreFile"
          />
          <button
            type="button"
            class="backup-save"
            :disabled="!restoreAllowed"
            @click="restoreFileInput?.click()"
          >
            {{ t('restore.import') }}
          </button>
        </div>

        <p v-if="restoreFileError" role="alert" class="backup-error">
          {{ t('restore.invalidFile') }}
        </p>

        <div class="backup-result" aria-live="polite">
          <h4 class="backup-result-label">{{ t('restore.lastResult') }}</h4>

          <p v-if="restoreStatusError" class="backup-error">
            {{ t('restore.statusError') }}
          </p>

          <p
            v-else
            :class="restoreState === 'success' ? 'backup-success'
              : restoreState === 'failed' ? 'backup-error'
              : ['queued', 'interrupted', 'unknown'].includes(restoreState)
                ? 'backup-busy' : 'backup-hint'"
          >
            {{ t(restoreState ? 'restore.status.' + restoreState : 'backup.loading') }}
          </p>
        </div>

        <dialog
          ref="restoreDialog"
          class="restore-dialog"
          aria-labelledby="restore-confirm-title"
          @close="restoreSelection = null"
        >
          <h3 id="restore-confirm-title">{{ t('restore.confirmTitle') }}</h3>

          <template v-if="restoreSelection">
            <p class="restore-filename">{{ restoreSelection.name }}</p>

            <p v-if="restoreSelection.date" class="backup-hint">
              {{ formatDate(restoreSelection.date) }}
            </p>

            <p>{{ t('restore.confirmWarning') }}</p>
            <p class="backup-hint">{{ t('restore.identityWarning') }}</p>

            <div class="restore-dialog-actions">
              <button type="button" class="backup-save" autofocus
                @click="restoreDialog?.close()">
                {{ t('common.cancel') }}
              </button>
              <button type="button" class="backup-save restore-confirm"
                :disabled="!restoreAllowed" @click="confirmRestore">
                {{ t('restore.confirm') }}
              </button>
            </div>
          </template>
        </dialog>
      </div>
    </section>
  </div>
</template>

<style scoped>
.backup-panel {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 25px;
  align-items: stretch;
  color: #f7f4ef;
}

.backup-section { min-width: 0; display: flex; flex-direction: column; }
.backup-history, .backup-panel > .backup-busy { grid-column: 1 / -1; }
.backup-subtitle {
  display: flex;
  align-items: center;
  gap: 13px;
  margin: 5px 0 17px;
  font-size: 25px;
  letter-spacing: -.025em;
  font-weight: 800;
  min-width: 0;
}
.backup-subtitle::before { content: ''; width: 36px; height: 3px; background: #e9a56e; flex-shrink: 0; }
.backup-subtitle::after { content: ''; height: 1px; background: #55666a; flex: 1; min-width: 10px; }
.backup-card {
  flex: 1;
  min-width: 0;
  padding: 23px;
  border: 1px solid #61767c;
  border-radius: 21px;
  background: linear-gradient(127deg,#35474e,#293b43 62%,#24353c);
  box-shadow: 0 17px 30px #07101575,inset 0 1px 0 #ffffff17;
}
.backup-automatic .backup-card,.backup-manual .backup-card {
  display: flex;
  flex-direction: column;
}
.backup-automatic .backup-card > .backup-save,.backup-manual-button { align-self: flex-start; }
.backup-automatic .backup-card > .backup-result { margin-top: auto; }
.backup-manual-status { display: flex; flex-direction: column; flex: 1; padding-top: 15px; }
.backup-manual-status > .backup-result { margin-top: auto; }
@media (max-width: 1120px) {
  .backup-panel { grid-template-columns: 1fr; }
}

.backup-description,
.backup-hint {
  font-size: 12px;
  line-height: 1.5;
  color: #c2cbcd;
}

.backup-description { margin: 0 0 12px; }
.backup-hint { margin: 10px 0; }

.backup-toggle {
  display: flex;
  gap: 10px;
  align-items: center;
  margin: 16px 0;
  font-weight: 700;
}

.backup-toggle input {
  width: 19px;
  height: 19px;
  accent-color: #86e3a8;
}

.backup-schedule {
  display: flex;
  flex-wrap: wrap;
  align-items: end;
  gap: 15px;
}

.backup-fields {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  flex: 1;
  max-width: 290px;
  min-width: 0;
}

.backup-fields label {
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.backup-fields label span {
  font-size: 12px;
  color: #c2cbcd;
}

.backup-fields select {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding: 10px;
  border: 1px solid #778487;
  border-radius: 9px;
  background: #1c2d34;
  color: #fff;
  font: inherit;
}

.backup-save {
  padding: 11px 17px;
  border: 1px solid #b68460;
  border-radius: 9px;
  background: #795642;
  color: #fff3e6;
  font: inherit;
  font-weight: 700;
  cursor: pointer;
}

.backup-save:disabled,
.backup-icon-button:disabled {
  opacity: .5;
  cursor: not-allowed;
}

.backup-result {
  margin-top: 15px;
  padding-top: 12px;
  border-top: 1px solid #61767c;
}

.backup-result-label {
  margin: 0 0 8px;
  font-size: 12px;
  font-weight: 700;
  color: #c2cbcd;
}

.backup-result-line {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 12px;
  font-size: 13px;
}

.backup-result-line > span { margin: 0; }

.backup-result-date {
  color: #c2cbcd;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

.backup-manual-request {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid #61767c;
}

.backup-success { color: #92e7af; }
.backup-error { color: #ffb6a8; }
.backup-busy { color: #e8bd80; }

.backup-history-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  margin: 10px 0;
}

.backup-counts {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 18px;
  color: #c2cbcd;
  font-size: 12px;
}

.backup-icon-button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-sizing: border-box;
  width: 30px;
  height: 30px;
  border: 1px solid #61767c;
  border-radius: 7px;
  background: #293b43;
  color: #e5c4a4;
  cursor: pointer;
  text-decoration: none;
}

.backup-icon-button:hover:not(:disabled) {
  background: #40545d;
  border-color: #b68460;
}

.backup-history-scroll {
  overflow-x: auto;
  overflow-y: hidden;
  border: 1px solid #61767c;
  border-radius: 9px;
  scrollbar-color: #778487 #24353c;
}

.backup-history-table {
  width: 100%;
  min-width: 440px;
  border-spacing: 0;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

.backup-history-table th {
  height: 35px;
  box-sizing: border-box;
  padding: 8px 10px;
  background: #24353c;
  color: #c2cbcd;
  text-align: left;
  white-space: nowrap;
  box-shadow: 0 1px 0 #61767c;
}

.backup-history-table td {
  height: 44px;
  box-sizing: border-box;
  padding: 6px 10px;
  border-bottom: 1px solid #52666d;
  white-space: nowrap;
}

.backup-history-table tbody tr:last-child td {
  border-bottom: 0;
}

.backup-history-table tbody tr:hover {
  background: #35474e;
}

.backup-history-table .backup-size {
  text-align: right;
}

.backup-history-table .backup-action {
  text-align: center;
  width: 90px;
}

.backup-action .backup-icon-button + .backup-icon-button {
  margin-left: 5px;
}

.restore-import {
  display: flex;
  justify-content: flex-end;
  margin-top: 15px;
}

.restore-dialog {
  box-sizing: border-box;
  width: min(460px, calc(100% - 32px));
  padding: 24px;
  border: 1px solid #61767c;
  border-radius: 16px;
  background: #293b43;
  color: #f7f4ef;
}

.restore-dialog::backdrop {
  background: rgba(0, 0, 0, .65);
}

.restore-dialog h3 {
  margin: 0 0 15px;
}

.restore-filename {
  overflow-wrap: anywhere;
  color: #e5c4a4;
  font-size: 13px;
}

.restore-dialog-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 20px;
}

.restore-confirm {
  background: #85483e;
  border-color: #bf786b;
}

.backup-history-footer {
  display: flex;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 12px;
  margin-top: 9px;
  color: #c2cbcd;
  font-size: 11px;
}

.backup-retention-note {
  margin-bottom: 0;
}

.backup-panel input:focus-visible,
.backup-panel select:focus-visible,
.backup-save:focus-visible,
.backup-icon-button:focus-visible,
.backup-history-scroll:focus-visible {
  outline: 2px solid #ecab73;
  outline-offset: 3px;
}

@media (max-width: 650px) {
  .backup-card { padding: 16px; }
  .backup-subtitle { font-size: 21px; gap: 10px; }
  .backup-subtitle::before { width: 25px; }

  .backup-fields {
    flex-basis: 100%;
    max-width: none;
  }

  .backup-schedule > button {
    align-self: flex-start;
  }
}

/* G1.4 - Finition des commandes. */
.backup-save{background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
.restore-dialog .backup-save:not(.restore-confirm),.backup-icon-button{background:var(--hma-secondary-face);border-color:var(--hma-secondary-edge);color:var(--hma-secondary-text);box-shadow:var(--hma-secondary-shadow)}
.backup-save.restore-confirm{background:var(--hma-danger-face);border-color:var(--hma-danger-edge);color:var(--hma-danger-text);box-shadow:var(--hma-danger-shadow)}
.backup-save:hover:not(:disabled),.backup-icon-button:hover:not(:disabled){filter:brightness(1.09)}
.backup-icon-button:hover:not(:disabled){background:var(--hma-secondary-face);border-color:var(--hma-secondary-edge)}
</style>
