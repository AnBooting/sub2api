import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { keysAPI } from '../keys'
import { buildGatewayUrl } from '../url'
import { generateMedia, listMediaKeys, type MediaRequest } from '../mediaCanvas'

vi.mock('../keys', () => ({ keysAPI: { list: vi.fn(), getById: vi.fn() } }))
vi.mock('../url', { spy: true })

const image: MediaRequest = { kind: 'image', keyId: 2, prompt: 'waves', model: 'gpt-image-1' }
const video: MediaRequest = { ...image, kind: 'video', model: 'grok-imagine-video' }
const active = { id: 2, status: 'active', key: 'dummy', name: 'art' }
const fetchMock = vi.fn()
const accepted = vi.fn()
const signal = new AbortController().signal
const json = (body: unknown) => new Response(JSON.stringify(body))

describe('media gateway', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', fetchMock)
    vi.mocked(keysAPI.getById).mockResolvedValue(active as Awaited<ReturnType<typeof keysAPI.getById>>)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    fetchMock.mockReset()
    vi.clearAllMocks()
    vi.useRealTimers()
  })

  it('only keeps active key names and IDs across pages', async () => {
    vi.mocked(keysAPI.list)
      .mockResolvedValueOnce({ items: [{ ...active, status: 'inactive' }], pages: 2 } as never)
      .mockResolvedValueOnce({ items: [active], pages: 2 } as never)
    expect(await listMediaKeys(signal)).toEqual([{ id: 2, name: 'art' }])
    expect(keysAPI.list).toHaveBeenLastCalledWith(2, 100, { status: 'active' }, { signal })
  })

  it('sends a single authenticated image POST and decodes base64', async () => {
    fetchMock.mockResolvedValueOnce(json({ data: [{ b64_json: 'iVBORw==' }] }))
    expect((await generateMedia(image, signal, accepted)).type).toBe('image/png')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith(`${location.origin}/v1/images/generations`, expect.objectContaining({
      method: 'POST', mode: 'same-origin', credentials: 'omit', redirect: 'error',
      headers: { Authorization: 'Bearer dummy', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: image.model, prompt: 'waves' })
    }))
  })

  it('loads public image URLs with no credentials', async () => {
    fetchMock.mockResolvedValueOnce(json({ data: [{ url: 'https://cdn.example/art.png' }] }))
      .mockResolvedValueOnce(new Response('png', { headers: { 'Content-Type': 'image/png' } }))
    await generateMedia(image, signal, accepted)
    const [url, init] = fetchMock.mock.calls[1]
    expect(url).toBe('https://cdn.example/art.png')
    expect(init.headers).toBeUndefined()
    expect(init.credentials).toBe('omit')
  })

  it('polls and downloads using the job ID, ignoring upstream URLs', async () => {
    vi.useFakeTimers()
    fetchMock.mockResolvedValueOnce(json({ request_id: 'job-42' }))
      .mockResolvedValueOnce(json({ status: 'pending' }))
      .mockResolvedValueOnce(json({ status: 'done', video: { url: 'https://cdn.example/a.mp4' } }))
      .mockResolvedValueOnce(new Response('movie', { headers: { 'Content-Type': 'application/octet-stream' } }))
    const result = generateMedia(video, signal, accepted)
    await vi.advanceTimersByTimeAsync(3000)
    expect((await result).type).toBe('video/mp4')
    expect(accepted).toHaveBeenCalledWith('job-42')
    expect(fetchMock.mock.calls.map(([url, init]) => [url, init.method, init.headers.Authorization])).toEqual([
      [`${location.origin}/v1/videos/generations`, 'POST', 'Bearer dummy'],
      [`${location.origin}/v1/videos/job-42`, 'GET', 'Bearer dummy'],
      [`${location.origin}/v1/videos/job-42`, 'GET', 'Bearer dummy'],
      [`${location.origin}/v1/videos/job-42/content`, 'GET', 'Bearer dummy']
    ])
  })

  it('resumes a failed video status check without another POST', async () => {
    fetchMock.mockResolvedValueOnce(json({ status: 'failed' }))
    await expect(generateMedia(video, signal, accepted, 'job-1')).rejects.toMatchObject({ code: 'failed' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0][1].method).toBe('GET')
  })

  it('does not use a key that was deactivated after selection', async () => {
    vi.mocked(keysAPI.getById).mockResolvedValueOnce({ ...active, status: 'inactive' } as never)
    await expect(generateMedia(image, signal, accepted)).rejects.toMatchObject({ code: 'rejected' })
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('stops before contacting a cross-origin gateway', async () => {
    vi.mocked(buildGatewayUrl).mockReturnValueOnce('https://other.example/v1/images/generations')
    await expect(generateMedia(image, signal, accepted)).rejects.toMatchObject({ code: 'rejected' })
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('rejects invalid paths and never follows them', async () => {
    fetchMock.mockResolvedValueOnce(json({ request_id: '../bad' }))
    await expect(generateMedia(video, signal, accepted)).rejects.toMatchObject({ code: 'invalid' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('does not resubmit when the gateway refuses generation', async () => {
    fetchMock.mockResolvedValueOnce(new Response('private detail', { status: 403 }))
    await expect(generateMedia(image, signal, accepted)).rejects.toMatchObject({ code: 'rejected' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})
