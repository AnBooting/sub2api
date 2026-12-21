import { ref, watch } from 'vue'
import { getUserBreakdown, type UserBreakdownParams } from '@/api/admin/dashboard'
import type { UserBreakdownItem } from '@/types'
import { isUsageStatsIncomplete } from '@/utils/usageStatsAvailability'

interface BreakdownScope {
  filters?: UserBreakdownParams
  startDate?: string
  endDate?: string
  source?: string
  enableBreakdown?: boolean
}

export function useUserBreakdown(scope: BreakdownScope) {
  const expandedKey = ref<string | null>(null)
  const breakdownItems = ref<UserBreakdownItem[]>([])
  const breakdownLoading = ref(false)
  const breakdownError = ref<'incomplete' | 'failed' | null>(null)
  let revision = 0

  function collapse() {
    revision++
    expandedKey.value = null
    breakdownItems.value = []
    breakdownLoading.value = false
    breakdownError.value = null
  }

  watch(() => [scope.filters, scope.startDate, scope.endDate, scope.source, scope.enableBreakdown], collapse, { deep: true })

  async function toggleBreakdown(key: string, row: UserBreakdownParams) {
    const closing = expandedKey.value === key
    collapse()
    if (closing) return

    // Reopening a row starts a distinct request even though the key is unchanged.
    const request = revision
    expandedKey.value = key
    breakdownLoading.value = true
    const params = { ...scope.filters, ...row }
    if (params.start_time || params.end_time) {
      delete params.start_date
      delete params.end_date
    } else {
      if (scope.startDate) params.start_date = scope.startDate
      if (scope.endDate) params.end_date = scope.endDate
    }

    try {
      const result = await getUserBreakdown(params)
      if (request === revision) breakdownItems.value = result.users ?? []
    } catch (error) {
      if (request === revision) breakdownError.value = isUsageStatsIncomplete(error) ? 'incomplete' : 'failed'
    } finally {
      if (request === revision) breakdownLoading.value = false
    }
  }

  return { expandedKey, breakdownItems, breakdownLoading, breakdownError, toggleBreakdown }
}
