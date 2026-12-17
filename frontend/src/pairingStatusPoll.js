// Poll only one pairing, with no overlapping requests.
export function startPairingStatusPoll({
  readStatus,
  onStatus,
  onError,
  setTimer = setTimeout,
  clearTimer = clearTimeout,
}) {
  const controller = new AbortController()
  let stopped = false
  let timer = null

  function stop() {
    stopped = true

    if (timer !== null) clearTimer(timer)
    timer = null

    controller.abort()
  }

  function schedule() {
    if (!stopped) timer = setTimer(poll, 3000)
  }

  async function poll() {
    timer = null
    if (stopped) return

    let status

    try {
      status = await readStatus(controller.signal)
    } catch (error) {
      if (stopped) return

      if (onError(error)) schedule()
      else stop()

      return
    }

    if (stopped) return

    if (onStatus(status)) schedule()
    else stop()
  }

  schedule()

  return stop
}
