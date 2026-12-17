import { keysAPI } from './keys'
import { buildGatewayUrl } from './url'

export const mediaModels = {
  image: ['gpt-image-1', 'gpt-image-1.5', 'gpt-image-2', 'grok-imagine-image'],
  video: ['grok-imagine-video', 'grok-imagine-video-1.5']
}

export type MediaKind = keyof typeof mediaModels
export type MediaRequest = { kind: MediaKind; prompt: string; model: string; keyId: number }
export type KeyOption = { id: number; name: string }

export class MediaError extends Error {
  constructor(readonly code: 'invalid' | 'failed' | 'rejected') {
    super(code)
  }
}

export async function listMediaKeys(signal: AbortSignal): Promise<KeyOption[]> {
  const options: KeyOption[] = []
  for (let page = 1; ; page++) {
    const { items, pages } = await keysAPI.list(page, 100, { status: 'active' }, { signal })
    for (const { id, name, key, status } of items) {
      if (status === 'active' && key) options.push({ id, name: name.includes(key) ? '' : name })
    }
    if (page >= pages || !pages || !items.length || signal.aborted) return options
  }
}

// Only fixed gateway paths and validated video IDs may reach this authenticated transport.
async function gateway(path: string, key: string, signal: AbortSignal, payload?: object) {
  const url = new URL(buildGatewayUrl(path), window.location.origin)
  if (url.origin !== window.location.origin || url.pathname !== path || url.search || url.hash) {
    throw new MediaError('rejected')
  }
  const response = await fetch(url.href, {
    method: payload ? 'POST' : 'GET',
    mode: 'same-origin',
    credentials: 'omit',
    redirect: 'error',
    cache: 'no-store',
    signal,
    headers: {
      Authorization: `Bearer ${key}`,
      ...(payload && { 'Content-Type': 'application/json' })
    },
    body: payload ? JSON.stringify(payload) : undefined
  })
  if (!response.ok) {
    throw new MediaError([401, 402, 403].includes(response.status) ? 'rejected' : 'failed')
  }
  return response
}

async function imageBlob(response: Response, responseSignal: AbortSignal) {
  const item = (await response.json())?.data?.[0]
  if (typeof item?.b64_json === 'string' && item.b64_json) {
    const bytes = Uint8Array.from(atob(item.b64_json), char => char.charCodeAt(0))
    const type = bytes[0] === 0xff ? 'image/jpeg' : bytes[0] === 0x52 ? 'image/webp' : 'image/png'
    return new Blob([bytes], { type })
  }
  if (typeof item?.url === 'string') {
    const url = new URL(item.url)
    if (url.protocol !== 'https:' || url.username || url.password) throw new MediaError('invalid')
    // Some providers return a public image URL. Never forward the gateway headers or cookies.
    const image = await fetch(url.href, { credentials: 'omit', redirect: 'error', referrerPolicy: 'no-referrer', signal: responseSignal })
    const blob = await image.blob()
    if (image.ok && blob.size && ['image/jpeg', 'image/png', 'image/webp'].includes(blob.type)) return blob
  }
  throw new MediaError('invalid')
}

function waitForPoll(signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    const cancel = () => {
      clearTimeout(timer)
      reject(signal.reason)
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', cancel)
      resolve()
    }, 3000)
    if (signal.aborted) cancel()
    else signal.addEventListener('abort', cancel, { once: true })
  })
}

async function videoBlob(id: string, key: string, signal: AbortSignal) {
  const path = `/v1/videos/${id}`
  for (;;) {
    const status = await (await gateway(path, key, signal)).json()
    if (status?.status === 'done') {
      if (!status.video?.url) throw new MediaError('invalid')
      const content = await gateway(`${path}/content`, key, signal)
      const blob = await content.blob()
      if (!blob.size) throw new MediaError('invalid')
      if (blob.type === 'application/octet-stream') return blob.slice(0, blob.size, 'video/mp4')
      if (!['video/mp4', 'video/webm'].includes(blob.type)) throw new MediaError('invalid')
      return blob
    }
    if (!['pending', 'queued', 'processing', 'in_progress'].includes(status?.status)) throw new MediaError('failed')
    await waitForPoll(signal)
  }
}

export async function generateMedia(
  request: MediaRequest,
  signal: AbortSignal,
  onAccepted: (id: string) => void,
  resumeId?: string
): Promise<Blob> {
  const { kind, prompt, model, keyId } = request
  if (!prompt.trim() || !mediaModels[kind].includes(model)) throw new MediaError('invalid')
  // Resolve the selected key only for this one operation. Never keep it on a node or in a store.
  const { key, status, id } = await keysAPI.getById(keyId)
  signal.throwIfAborted()
  if (status !== 'active' || !key || id !== keyId) throw new MediaError('rejected')
  if (kind === 'image') {
    const image = await gateway('/v1/images/generations', key, signal, {
      model, prompt,
      ...(model.startsWith('grok-') && { response_format: 'b64_json' })
    })
    return imageBlob(image, signal)
  }
  let taskId = resumeId
  if (taskId === undefined) {
    const created = await gateway('/v1/videos/generations', key, signal, { model, prompt })
    const job = await created.json()
    taskId = job?.request_id ?? job?.id ?? job?.data?.request_id ?? job?.data?.id ?? job?.task_id
  }
  if (typeof taskId !== 'string' || !/^[A-Za-z0-9_-]+$/.test(taskId)) throw new MediaError('invalid')
  onAccepted(taskId)
  return videoBlob(taskId, key, signal)
}
