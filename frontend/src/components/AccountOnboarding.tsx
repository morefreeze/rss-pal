import { getFeeds } from '../api/client'
import { hasUserActivated, markUserActivated, USER_ACTIVATED_EVENT } from '../utils/activationState'
import type { User } from '../App'
import { useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { AccountSetupModal, NicknameOnboarding } from './NicknameSetup'

export default function AccountOnboarding({ user, onSaved }: { user: User; onSaved: (user: User) => void }) {
  const location = useLocation()
  const navigate = useNavigate()
  const [activatedUser, setActivatedUser] = useState<number | null>(() => hasUserActivated(user.id) ? user.id : null)
  const [activationVisit, setActivationVisit] = useState<string | null>(null)
  const visit = useRef(location.key)
  visit.current = location.key
  useEffect(() => {
    let active = true
    let activatedDuringCheck = false
    setActivatedUser(hasUserActivated(user.id) ? user.id : null)
    setActivationVisit(null)
    const onActivation = (event: Event) => {
      if ((event as CustomEvent<{ userId: number }>).detail?.userId !== user.id) return
      activatedDuringCheck = true
      // Let the subscription flow and first read finish before account setup.
      setActivationVisit(visit.current)
      setActivatedUser(user.id)
    }
    window.addEventListener(USER_ACTIVATED_EVENT, onActivation)
    if ((user.needs_password || user.needs_nickname) && !hasUserActivated(user.id)) {
      void getFeeds().then(feeds => {
        if (active && !activatedDuringCheck && feeds?.length) {
          markUserActivated(user.id)
          setActivatedUser(user.id)
          setActivationVisit(null) // Existing subscribers retain the normal prompt.
        }
      }).catch(() => { /* A failed feed check must not interrupt first reading. */ })
    }
    return () => { active = false; window.removeEventListener(USER_ACTIVATED_EVENT, onActivation) }
  }, [user.id, user.needs_password, user.needs_nickname])
  useEffect(() => {
    if (activationVisit !== null && activationVisit !== location.key) setActivationVisit(null)
  }, [activationVisit, location.key])
  const key = `rsspal:password-skipped:${user.id}`
  const [dismissed, setDismissed] = useState(false)
  useEffect(() => {
    if (user.needs_password && location.pathname === '/settings') {
      sessionStorage.setItem(key, '1')
      setDismissed(true)
    }
  }, [key, user.needs_password, location.pathname])
  // A password prompt owns this login's onboarding, even after the user sets it.
  if (activatedUser !== user.id || activationVisit === location.key || /^\/articles\/[^/]+/.test(location.pathname)) return null
  if (dismissed || sessionStorage.getItem(key) || location.pathname === '/settings') return null
  if (user.needs_password) {
    const dismiss = () => { sessionStorage.setItem(key, '1'); setDismissed(true) }
    return <AccountSetupModal title="设置登录密码" onClose={dismiss}>
      <p className="mb-2">你还没有设置登录密码。设置后，可使用用户名和密码登录。</p>
      <div className="flex gap-2" style={{ flexWrap: 'wrap' }}>
        <button type="button" onClick={() => { dismiss(); navigate('/settings#account') }}>去设置密码</button>
        <button type="button" className="secondary" onClick={dismiss}>稍后设置</button>
      </div>
    </AccountSetupModal>
  }
  return <NicknameOnboarding user={user} onSaved={onSaved} />
}
