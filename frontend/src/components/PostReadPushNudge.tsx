import { useEffect, useState } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { hasUserActivated, USER_ACTIVATED_EVENT } from '../utils/activationState'
import { isMobilePushEnrolled, supportsMobilePush } from '../utils/mobilePushDevice'
import './PostReadPushNudge.css'

function stored(key: string) {
  try { return localStorage.getItem(key) === '1' } catch { return false }
}

export default function PostReadPushNudge({ userID }: { userID?: number }) {
  const { pathname } = useLocation()
  const [, refresh] = useState(0)
  const [dismissedUser, setDismissedUser] = useState<number>()
  const [visitedUser, setVisitedUser] = useState<number>()
  useEffect(() => {
    if (!userID || !/^\/articles\/[1-9][0-9]*$/.test(pathname)) return
    try { localStorage.setItem(`rsspal:push-nudge-read:${userID}`, '1') } catch { /* keep visit in memory */ }
    setVisitedUser(userID)
  }, [pathname, userID])
  useEffect(() => {
    const update = () => refresh(value => value + 1)
    const media = window.matchMedia?.('(max-width: 767px)')
    media?.addEventListener?.('change', update)
    window.addEventListener(USER_ACTIVATED_EVENT, update)
    window.addEventListener('refresh-unread', update)
    window.addEventListener('storage', update)
    return () => {
      media?.removeEventListener?.('change', update)
      window.removeEventListener(USER_ACTIVATED_EVENT, update)
      window.removeEventListener('refresh-unread', update)
      window.removeEventListener('storage', update)
    }
  }, [])
  // Never interrupt the reader or settings; a stored visit survives list reloads.
  if (!userID || pathname !== '/articles' || !hasUserActivated(userID) ||
      (visitedUser !== userID && !stored(`rsspal:push-nudge-read:${userID}`)) ||
      isMobilePushEnrolled(userID) || dismissedUser === userID || stored(`rsspal:push-nudge-dismissed:${userID}`) ||
      (!supportsMobilePush() && !window.matchMedia?.('(max-width: 767px)').matches)) return null

  function dismiss() {
    try { localStorage.setItem(`rsspal:push-nudge-dismissed:${userID}`, '1') } catch { /* dismiss for this visit */ }
    setDismissedUser(userID)
  }

  return <aside className="post-read-push-nudge" aria-label="新文章提醒">
    <div><strong>有新文章时，每天定时提醒你？</strong>
      <p>默认每天 09:00 与 20:00 推送精选新文章，22:00–08:00 免打扰，点击直达正文。</p></div>
    <div className="post-read-push-actions">
      <Link className="post-read-push-enable" to="/settings#account" onClick={dismiss}>去开启提醒</Link>
      <button className="btn-ghost" type="button" onClick={dismiss}>暂不需要</button>
    </div>
  </aside>
}
