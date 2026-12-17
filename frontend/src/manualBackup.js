import { computed, ref } from 'vue'
import {
  adminManualBackupState,
  adminStartManualBackup,
  ApiError,
} from './adminAuth.js'

export const manualBackupRefreshInterval = 5000

// Poll only while the settings panel is mounted.
// A failed request never triggers another POST automatically.
export function createManualBackupTracker({
  read = adminManualBackupState,
  request = adminStartManualBackup,
  onUnauthorized = () => {},
  schedule = setTimeout,
  unschedule = clearTimeout,
} = {}) {
  const state = ref(null)
  const statusError = ref(false)
  const requestError = ref('')
  const submitting = ref(false)

  let active = false
  let timer = null
  let readController = null

  const canStart = computed(() =>
    !!state.value &&
    !state.value.busy &&
    !statusError.value &&
    !submitting.value)

  function clearPoll() {
    if (timer !== null) {
      unschedule(timer)
      timer = null
    }
  }

  function cancelRead() {
    const controller = readController
    readController = null
    controller?.abort()
  }

  function stop() {
    active = false
    clearPoll()
    cancelRead()
    state.value = null
  }

  function unauthorized() {
    stop()
    onUnauthorized()
  }

  function schedulePoll() {
    if (!active || submitting.value || timer !== null) return

    timer = schedule(() => {
      timer = null
      return refresh()
    }, manualBackupRefreshInterval)
  }

  async function refresh() {
    if (!active || submitting.value || readController) return

    clearPoll()

    const controller = new AbortController()
    readController = controller

    try {
      const result = await read(controller.signal)

      if (active && readController === controller) {
        state.value = result
        statusError.value = false
      }
    } catch (err) {
      if (active && readController === controller) {
        if (err instanceof ApiError && err.status === 401) {
          unauthorized()
        } else {
          statusError.value = true
        }
      }
    } finally {
      if (readController === controller) {
        readController = null
        schedulePoll()
      }
    }
  }

  async function start(csrfToken) {
    if (!active || !canStart.value) return

    submitting.value = true
    requestError.value = ''

    clearPoll()
    cancelRead()

    try {
      const result = await request(csrfToken)

      if (active) {
        state.value = result
        statusError.value = false
      }
    } catch (err) {
      if (active) {
        if (err instanceof ApiError && err.status === 401) {
          unauthorized()
        } else {
          statusError.value = true

          switch (err instanceof ApiError ? err.status : 0) {
            case 409:
              requestError.value = 'backup.manualBusy'
              break
            case 503:
              requestError.value = 'backup.manualUnavailable'
              break
            case 403:
              requestError.value = 'backup.manualForbidden'
              break
            default:
              requestError.value = 'backup.manualRequestUnknown'
          }
        }
      }
    } finally {
      submitting.value = false

      // Recover the authoritative state, including after
      // an uncertain response or another browser's request.
      if (active) await refresh()
    }
  }

  function mount() {
    if (active) return
    active = true
    return refresh()
  }

  return {
    state,
    statusError,
    requestError,
    submitting,
    canStart,
    mount,
    stop,
    start,
  }
}
