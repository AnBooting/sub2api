import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { VueFlow } from '@xyflow/vue'
import MediaCanvasView from '../MediaCanvasView.vue'
import { keysAPI } from '@/api/keys'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/api/keys', () => ({ keysAPI: { list: vi.fn(), getById: vi.fn() } }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/BaseDialog.vue', () => ({ default: { props: ['show'], template: '<div v-if="show" role="dialog"><slot /></div>' } }))

const entry = { id: 3, name: 'Sketch', status: 'active', key: 'private-test-value' }
const fetchMock = vi.fn()
const revoke = vi.fn()
const json = (body: unknown) => new Response(JSON.stringify(body))
let wrapper: VueWrapper

function button(key: string, index = 0) {
  const buttons = wrapper.findAll('button').filter(b => b.text() === `mediaCanvas.${key}`)
  if (!buttons[index]) throw new Error(`missing ${key}: ${wrapper.text()}`)
  return buttons[index]
}

beforeEach(async () => {
  vi.stubGlobal('fetch', fetchMock)
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:mock')
    static revokeObjectURL = revoke
  })
  vi.mocked(keysAPI.list).mockResolvedValue({ items: [entry], pages: 1 } as never)
  vi.mocked(keysAPI.getById).mockResolvedValue(entry as never)
  wrapper = mount(MediaCanvasView)
  await flushPromises()
})

afterEach(() => {
  if (wrapper?.exists()) wrapper.unmount()
  vi.unstubAllGlobals()
  vi.resetAllMocks()
})

async function fill() {
  await wrapper.get('select[aria-label="mediaCanvas.key"]').setValue('3')
  await wrapper.get('textarea').setValue('Sketch waves')
}

describe('MediaCanvasView', () => {
  it('requires an active key and nonempty prompt, links a single job and releases the preview', async () => {
    expect(wrapper.text()).toContain(entry.name)
    expect(wrapper.html()).not.toContain(entry.key)
    expect(button('generate').attributes('disabled')).toBeDefined()
    await fill()
    fetchMock.mockResolvedValueOnce(json({ data: [{ b64_json: 'iVBORw==' }] }))
    const submit = button('generate')
    await Promise.all([submit.trigger('click'), submit.trigger('click')])
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(wrapper.getComponent(VueFlow).props('nodes')).toHaveLength(2)
    expect(wrapper.getComponent(VueFlow).props('edges')).toMatchObject([{ source: '1', target: '2' }])
    expect(wrapper.get('img').attributes('src')).toBe('blob:mock')
    expect(wrapper.get('a').attributes('download')).toBe('canvas-2.png')
    await button('view').trigger('click')
    expect(wrapper.get('[role=dialog]').text()).toContain('Sketch waves')
    wrapper.unmount()
    expect(revoke).toHaveBeenCalledWith('blob:mock')
  })

  it('isolates pending work, shows a failed sibling, and resumes video without a second create', async () => {
    await fill()
    await button('video').trigger('click')
    fetchMock.mockResolvedValueOnce(json({ request_id: 'job-1' }))
      .mockResolvedValueOnce(json({ status: 'pending' }))
      .mockResolvedValueOnce(new Response('sensitive', { status: 403 }))
    await button('generate').trigger('click')
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await button('add').trigger('click')
    await wrapper.findAll('textarea')[1].setValue('New task')
    await button('generate').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('mediaCanvas.rejected')
    expect(wrapper.text()).not.toContain('sensitive')
    await button('cancel').trigger('click')
    expect(fetchMock.mock.calls[1][1].signal.aborted).toBe(true)
    expect(wrapper.text()).toContain('mediaCanvas.stopped')
    fetchMock.mockResolvedValueOnce(json({ status: 'done', video: { url: 'https://example.org/a.mp4' } }))
      .mockResolvedValueOnce(new Response('video', { headers: { 'Content-Type': 'video/mp4' } }))
    await button('resume').trigger('click')
    await flushPromises()
    expect(wrapper.get('video').attributes('src')).toBe('blob:mock')
    expect(fetchMock.mock.calls.map(([, init]) => init.method)).toEqual(['POST', 'GET', 'POST', 'GET', 'GET'])
    expect(wrapper.getComponent(VueFlow).props('edges')).toHaveLength(2)
  })

  it('handles empty lists and refresh failures without creating a job', async () => {
    vi.mocked(keysAPI.list).mockResolvedValueOnce({ items: [], pages: 0 } as never)
    const refresh = wrapper.get('[aria-label="mediaCanvas.refresh"]')
    await refresh.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('mediaCanvas.noKeys')
    vi.mocked(keysAPI.list).mockRejectedValueOnce(new Error('secret details'))
    await refresh.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('mediaCanvas.keyError')
    expect(wrapper.text()).not.toContain('secret details')
    await wrapper.get('textarea').setValue('A new image')
    expect(button('generate').attributes('disabled')).toBeDefined()
    expect(fetchMock).not.toHaveBeenCalled()
    await wrapper.get('[aria-label="mediaCanvas.remove"]').trigger('click')
    await button('empty').trigger('click')
    expect(wrapper.findAll('textarea')).toHaveLength(1)
  })
})
