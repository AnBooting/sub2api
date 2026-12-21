import { readonly, ref } from 'vue'

const storageKey = 'sub2.interface'
const classic = ref(localStorage.getItem(storageKey) === 'classic')
export const isClassic = readonly(classic)

export function setClassic(enabled: boolean) {
  classic.value = enabled
  if (enabled) localStorage.setItem(storageKey, 'classic')
  else localStorage.removeItem(storageKey)
}
