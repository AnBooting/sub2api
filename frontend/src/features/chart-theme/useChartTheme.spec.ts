import { effectScope } from 'vue'
import { expect, it } from 'vitest'
import { useChartTheme } from './useChartTheme'

it('updates mounted charts when the interface changes without changing light/dark mode', async () => {
  const style = document.createElement('style')
  style.textContent = 'html { --c-cobalt-500: 0 114 191 } html.classic { --c-cobalt-500: 20 184 166 }'
  document.head.append(style)
  const scope = effectScope()
  try {
    const { palette } = scope.run(useChartTheme)!
    expect(palette.value.series[0]).toBe('rgb(0 114 191)')
    document.documentElement.classList.add('classic')
    await Promise.resolve()
    expect(palette.value.series[0]).toBe('rgb(20 184 166)')
    document.documentElement.classList.remove('classic')
    await Promise.resolve()
    expect(palette.value.series[0]).toBe('rgb(0 114 191)')
  } finally {
    scope.stop()
    style.remove()
    document.documentElement.classList.remove('classic')
  }
})
