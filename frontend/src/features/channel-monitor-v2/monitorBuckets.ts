import type { MonitorCoverage, MonitorMatrixBucket } from '@/api/channelMonitorV2'

export function monitorBucketStarts(coverage: MonitorCoverage) {
  // X-axis always spans the UI-selected range [requested_start, requested_end).
  // Partial backfill leaves empty cells until coverage_start/data_through fill in.
  const step = Math.max(60, coverage.bucket_seconds) * 1000
  const requestedStart = new Date(coverage.requested_start).getTime()
  const requestedEndRaw = coverage.requested_end
    ? new Date(coverage.requested_end).getTime()
    : NaN
  // Fallback for older payloads without requested_end.
  const dataThrough = new Date(coverage.data_through).getTime()
  const end = Number.isFinite(requestedEndRaw) && requestedEndRaw > requestedStart
    ? requestedEndRaw
    : dataThrough
  if (![requestedStart, end].every(Number.isFinite) || requestedStart >= end) return []
  const starts: string[] = []
  for (let cursor = Math.floor(requestedStart / step) * step; cursor < end; cursor += step) {
    starts.push(new Date(cursor).toISOString())
  }
  return starts
}

export function monitorTimeline(coverage: MonitorCoverage, buckets: MonitorMatrixBucket[]) {
  const byTime = new Map(buckets.map(b => [new Date(b.bucket_start).toISOString(), b]))
  return monitorBucketStarts(coverage).map(time => ({ time, bucket: byTime.get(time) }))
}
