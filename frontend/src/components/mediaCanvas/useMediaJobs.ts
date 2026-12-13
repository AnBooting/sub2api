import { onBeforeUnmount, reactive } from 'vue'
import { generateMedia, MediaError, type MediaRequest } from '@/api/mediaCanvas'

type Result = {
  source: string
  request: MediaRequest
  state: 'waiting' | 'done' | 'failed' | 'stopped' | 'timeout' | 'invalid' | 'rejected'
  taskId?: string
  url?: string
  filename?: string
}

export function useMediaJobs() {
  const jobs = reactive<Record<string, Result>>({})
  const pending = new Map<string, AbortController>()

  function busy(source: string) {
    return Object.values(jobs).some(job => job.source === source && job.state === 'waiting')
  }

  function stop(id: string, timeout = false) {
    pending.get(id)?.abort()
    pending.delete(id)
    jobs[id].state = timeout ? 'timeout' : 'stopped'
  }

  function discard(id: string) {
    if (!jobs[id]) return
    stop(id)
    const url = jobs[id].url
    if (url) URL.revokeObjectURL(url)
    delete jobs[id]
  }

  async function run(id: string, source: string, request: MediaRequest) {
    if (busy(source)) return
    jobs[id] ??= { source, request, state: 'waiting' }
    const job = jobs[id]
    job.state = 'waiting'
    const controller = new AbortController()
    pending.set(id, controller)
    const timer = setTimeout(() => {
      if (pending.get(id) === controller) stop(id, true)
    }, 600_000)
    try {
      const blob = await generateMedia(job.request, controller.signal, taskId => {
        if (!controller.signal.aborted) job.taskId = taskId
      }, job.taskId)
      if (controller.signal.aborted) return
      job.filename = `canvas-${id}.${blob.type.split('/')[1]}`
      job.url = URL.createObjectURL(blob)
      job.state = 'done'
    } catch (error) {
      if (!controller.signal.aborted) job.state = error instanceof MediaError ? error.code : 'failed'
    } finally {
      clearTimeout(timer)
      if (pending.get(id) === controller) pending.delete(id)
    }
  }

  function resume(id: string) {
    const job = jobs[id]
    if (job.taskId && !job.url) void run(id, job.source, job.request)
  }

  onBeforeUnmount(() => Object.keys(jobs).forEach(discard))
  return { jobs, busy, stop, discard, run, resume }
}
