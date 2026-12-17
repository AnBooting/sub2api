import type { BatchImageReferenceImage } from '@/api/batchImage'

export type ImageSettings = {
  keyId: number
  model: string
  size: '1K' | '2K' | '4K'
  ratio: string
}

export type Shot = {
  localId: string
  custom_id: string
  prompt: string
  output_count: number
  reference_images: BatchImageReferenceImage[]
  x: number
  y: number
  duration: number
  picture?: string
  outputs?: string[]
  run?: ImageSettings & { prompt: string; references: string[]; completed: number; failure?: string }
}

export interface Project {
  id: string
  title: string
  shots: Shot[]
  zoom: number
  x: number
  y: number
}

export async function openProjects(userId: number) {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('sub2-canvas-' + userId, 1)
    request.onupgradeneeded = () => request.result.createObjectStore('projects', { keyPath: 'id' })
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
  return {
    list: () =>
      new Promise<Project[]>((resolve, reject) => {
        const request = db.transaction('projects').objectStore('projects').getAll()
        request.onsuccess = () => resolve(request.result)
        request.onerror = () => reject(request.error)
      }),
    save: (project: Project) =>
      new Promise<void>((resolve, reject) => {
        const tx = db.transaction('projects', 'readwrite')
        tx.objectStore('projects').put(project)
        tx.oncomplete = () => resolve()
        tx.onabort = () => reject(tx.error)
      }),
    close: () => db.close()
  }
}
