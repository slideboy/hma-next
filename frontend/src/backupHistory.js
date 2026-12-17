import { ref } from 'vue'
import {
  adminBackupResults,
  adminBackupArchives,
  ApiError,
} from './adminAuth.js'

export const backupHistoryRefreshInterval = 5000

export function createBackupHistoryTracker({
  readResults = adminBackupResults,
  readArchives = adminBackupArchives,
  onUnauthorized = () => {},
  schedule = setTimeout,
  unschedule = clearTimeout,
} = {}) {
  const results = ref(null)
  const archives = ref(null)
  const resultsError = ref(false)
  const archivesError = ref(false)
  const refreshing = ref(false)

  let active = false
  let timer = null
  let controller = null

  function clearPoll() {
    if (timer !== null) {
      unschedule(timer)
      timer = null
    }
  }

  function stop() {
    active = false
    clearPoll()

    const pending = controller
    controller = null
    pending?.abort()

    refreshing.value = false
    results.value = null
    archives.value = null
    resultsError.value = false
    archivesError.value = false
  }

  async function refresh() {
    if (!active || controller) return

    clearPoll()

    const current = new AbortController()

    controller = current
    refreshing.value = true

    try {
      const [result, inventory] = await Promise.allSettled([
        readResults(current.signal),
        readArchives(current.signal),
      ])

      if (!active || controller !== current) return

      const unauthorized = [result, inventory].some(
        item => item.status === 'rejected' &&
          item.reason instanceof ApiError &&
          item.reason.status === 401,
      )

      if (unauthorized) {
        stop()
        onUnauthorized()
        return
      }

      resultsError.value = result.status === 'rejected'
      archivesError.value = inventory.status === 'rejected'

      if (result.status === 'fulfilled') {
        results.value = result.value
      }

      if (inventory.status === 'fulfilled') {
        archives.value = inventory.value
      }
    } finally {
      if (controller === current) {
        controller = null
        refreshing.value = false

        if (active) {
          timer = schedule(() => {
            timer = null
            return refresh()
          }, backupHistoryRefreshInterval)
        }
      }
    }
  }

  function mount() {
    if (active) return
    active = true
    return refresh()
  }

  return {
    results,
    archives,
    resultsError,
    archivesError,
    refreshing,
    refresh,
    mount,
    stop,
  }
}
