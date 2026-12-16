import { buildGatewayUrl } from '@/api/url'
import type { Shot } from './projects'

export const sizes = { '1K': '1024x1024', '2K': '2048x2048', '4K': '3840x2160' }
export async function generateImage(
  key: string,
  platform: string,
  model: string,
  size: keyof typeof sizes,
  shot: Shot
) {
  const gemini = platform === 'gemini'
  const headers: Record<string, string> = {}
  let body: BodyInit
  let path: string
  if (gemini) {
    headers['x-goog-api-key'] = key
    headers['Content-Type'] = 'application/json'
    path = '/v1beta/models/' + encodeURIComponent(model) + ':generateContent'
    const refs = shot.reference_images.map((r) => ({ inlineData: { mimeType: r.mime_type, data: r.data } }))
    body = JSON.stringify({
      contents: [{ role: 'user', parts: [...refs, { text: shot.prompt }] }],
      generationConfig: { responseModalities: ['TEXT', 'IMAGE'], imageConfig: { imageSize: size } }
    })
  } else {
    headers.Authorization = 'Bearer ' + key
    const fields = { model, prompt: shot.prompt, size: sizes[size] }
    if (shot.reference_images.length) {
      path = '/v1/images/edits'
      const form = new FormData()
      for (const [name, value] of Object.entries(fields)) form.append(name, value)
      for (const r of shot.reference_images) {
        const bytes = Uint8Array.from(atob(r.data!), (c) => c.charCodeAt(0))
        form.append('image', new Blob([bytes], { type: r.mime_type }), 'input.' + r.mime_type.split('/')[1])
      }
      body = form
    } else {
      headers['Content-Type'] = 'application/json'
      path = '/v1/images/generations'
      body = JSON.stringify(fields)
    }
  }
  const res = await fetch(buildGatewayUrl(path), {
    method: 'POST',
    headers,
    body,
    redirect: 'error',
    credentials: 'omit'
  })
  if (!res.ok) throw new Error('HTTP ' + res.status)
  const data = await res.json()
  if (gemini) {
    const part = data.candidates?.[0]?.content?.parts?.find(
      (p: { inlineData?: unknown }) => p.inlineData
    )?.inlineData
    if (part?.data) return 'data:' + part.mimeType + ';base64,' + part.data
  } else {
    const image = data.data?.[0]
    if (image?.b64_json) return 'data:image/png;base64,' + image.b64_json
    if (image?.url && /^https:\/\//.test(image.url)) return String(image.url)
  }
  throw new Error('No image in response')
}
