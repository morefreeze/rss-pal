import { useEffect } from 'react'
import { initWebAnalytics } from '../utils/telemetry'

export default function WebAnalytics() {
  useEffect(() => {
    void initWebAnalytics()
  }, [])

  return null
}
