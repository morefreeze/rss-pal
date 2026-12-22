import { useEffect, useRef } from 'react'
import { useLocation } from 'react-router-dom'
import { isLoggedIn } from '../api/client'

import { isTrafficCollectionExcluded } from '../utils/telemetry'
import { recordFunnelVisit } from '../utils/funnel'

const visitorKey = 'rsspal.traffic.visitor'
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const publicPage = /^\/$|^\/(?:login|register|capture|extension-config|packs(?:\/[^/]+)?|share\/[^/]+)\/?$/i
const privatePage = /^\/(?:articles(?:\/\d+)?|explore(?:\/articles\/\d+)?|feeds(?:\/health)?|daily|weekly|clip|interests|stats|history|settings)\/?$/i

function hasCampaignParams(rawQuery: string): boolean {
  if (!rawQuery) return false
  const params = new URLSearchParams(rawQuery)
  return Boolean(params.get('utm_source') || params.get('utm_campaign'))
}

function landingSource(search: string, hash = ''): string {
  if (hasCampaignParams(search)) return 'campaign'
  const hashQueryIndex = hash.indexOf('?')
  if (hashQueryIndex >= 0 && hasCampaignParams(hash.slice(hashQueryIndex + 1))) return 'campaign'
  if (!document.referrer) return 'direct'
  try {
    return new URL(document.referrer).origin === window.location.origin ? 'internal' : 'external'
  } catch {
    return 'direct'
  }
}

export default function SiteTraffic() {
  const { pathname, search, hash } = useLocation()
  const lastPath = useRef('')
  const entrance = useRef(landingSource(search, hash))
  const reported = useRef(false)

  useEffect(() => {
    if (lastPath.current === pathname) return
    lastPath.current = pathname
    // Admins, explicit no-track devices and automation browsers must not pollute
    // the first-party traffic / funnel tables (Umami is gated by the same predicate).
    if (isTrafficCollectionExcluded()) return
    recordFunnelVisit(pathname, search, isLoggedIn())
    if (!window.crypto?.randomUUID) return

    try {
      if (!publicPage.test(pathname) && !(privatePage.test(pathname) && isLoggedIn())) return
      let visitor = localStorage.getItem(visitorKey)
      if (!visitor || !uuid.test(visitor)) {
        visitor = window.crypto.randomUUID()
        localStorage.setItem(visitorKey, visitor)
      }
      const source = reported.current ? 'internal' : entrance.current
      reported.current = true
      void fetch('/api/traffic/page-view', {
        method: 'POST',
        credentials: 'omit',
        headers: { 'Content-Type': 'application/json' },
        referrerPolicy: 'no-referrer',
        keepalive: true,
        body: JSON.stringify({ event: window.crypto.randomUUID(), visitor, source }),
      }).catch(() => {})
    } catch {
      // Traffic collection must never interrupt navigation.
    }
  }, [pathname])

  return null
}
