import { afterEach, describe, expect, it, vi } from 'vitest'
import { generateImage } from '../generate'
import { example, gatewayRoot } from '../examples'
import type { Shot } from '../projects'

const shot: Shot = {
  localId: 'a',
  custom_id: 'a',
  x: 0,
  y: 0,
  duration: 3,
  prompt: 'lake',
  output_count: 1,
  reference_images: [{ mime_type: 'image/webp', data: 'YWJj' }]
}

afterEach(() => vi.unstubAllGlobals())

describe('canvas image requests', () => {
  it('sends Gemini references with the selected resolution and reads the image after a text part', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValue(
        Response.json({
          candidates: [
            { content: { parts: [{ text: 'ok' }, { inlineData: { mimeType: 'image/webp', data: 'YWJj' } }] } }
          ]
        })
      )
    vi.stubGlobal('fetch', fetch)
    expect(await generateImage('fixture', 'gemini', 'nano', '2K', shot)).toBe('data:image/webp;base64,YWJj')
    const [url, init] = fetch.mock.calls[0]
    expect(url).toMatch(/\/v1beta\/models\/nano:generateContent$/)
    expect(init.headers['x-goog-api-key']).toBe('fixture')
    const body = JSON.parse(init.body)
    expect(body.generationConfig.imageConfig.imageSize).toBe('2K')
    expect(body.contents[0].parts).toEqual([
      { inlineData: { mimeType: 'image/webp', data: 'YWJj' } },
      { text: 'lake' }
    ])
  })

  it('switches from JSON generation to multipart edits when a reference is added', async () => {
    const fetch = vi.fn().mockImplementation(async () => Response.json({ data: [{ b64_json: 'YWJj' }] }))
    vi.stubGlobal('fetch', fetch)
    await generateImage('fixture', 'openai', 'image', '1K', { ...shot, reference_images: [] })
    expect(fetch.mock.calls[0][0]).toMatch(/\/v1\/images\/generations$/)
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      model: 'image',
      prompt: 'lake',
      size: '1024x1024'
    })
    expect(await generateImage('fixture', 'openai', 'image', '2K', shot)).toBe('data:image/png;base64,YWJj')
    const [url, init] = fetch.mock.calls[1]
    expect(url).toMatch(/\/v1\/images\/edits$/)
    expect(init.headers).toEqual({ Authorization: 'Bearer fixture' })
    expect(init.body.get('image')).toMatchObject({ type: 'image/webp', size: 3 })
    expect(init.body.get('size')).toBe('2048x2048')
  })

  it('surfaces the status code without internal error details', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('internal details', { status: 503 })))
    await expect(generateImage('fixture', 'gemini', 'nano', '1K', shot)).rejects.toThrow(/^HTTP 503$/)
  })
})

it('keeps gateway prefixes and shell-quotes model names in copied examples', () => {
  const command = example(
    gatewayRoot('https://example.org/gateway/v1/'),
    'Responses',
    "model's",
    false,
    'curl'
  )
  expect(command).toContain("'https://example.org/gateway/v1/responses'")
  expect(command).toContain("model'\\''s")
})
