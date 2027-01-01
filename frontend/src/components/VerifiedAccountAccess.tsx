import { emitFunnel } from '../utils/funnel'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { getRegistrationConfig } from '../api/client'
import {
  currentAccountID,
  persistAccountSession,
  requestEmailCode,
  verifyEmailCode,
  startAccountOAuth,
  type AuthMethods,
  type AccountProvider,
} from '../api/accountAuth'
import { verifyTencentCaptcha } from '../utils/tencentCaptcha'
import RegistrationChallenge from './RegistrationChallenge'
import { authErrorMessage } from '../utils/authError'
import AccountProviderIcon from './AccountProviderIcon'
import { createQQOAuthPopup, QQPopupError } from '../utils/qqOAuthPopup'
import { safeAccountReturn } from '../api/accountAuth'
type Props = {
  methods: AuthMethods
  mode: 'login' | 'register' | 'bind'
  returnTo: string
  primaryForm?: ReactNode
  rememberSession?: { value: boolean; onChange: (value: boolean) => void }
  children?: ReactNode
  onSuccess?: (user: {
    id: number
    username: string
    is_admin: boolean
  }) => void
  onBound?: () => void
}
export default function VerifiedAccountAccess({
  methods,
  mode,
  returnTo,
  onSuccess,
  onBound,
  primaryForm,
  rememberSession,
  children,
}: Props) {
  const binding = mode === 'bind'
  const [email, setEmail] = useState(''),
    [code, setCode] = useState(''),
    [challenge, setChallenge] = useState(''),
    [cooldown, setCooldown] = useState(0),
    [localRemember, setLocalRemember] = useState(true),
    [error, setError] = useState(''),
    [busy, setBusy] = useState(false),
    [activity, setActivity] = useState<'sending' | 'verifying' | 'oauth' | null>(null),
    [sent, setSent] = useState(false)
  const remember = rememberSession?.value ?? localRemember
  const setRemember = rememberSession?.onChange ?? setLocalRemember
  const [captcha, setCaptcha] = useState<{
      available: boolean
      site_key: string
      provider: string
    } | null>(null),
    [proof, setProof] = useState(''),
    [attempt, setAttempt] = useState(0)
  const qqPopup = useRef<ReturnType<typeof createQQOAuthPopup> | null>(null)
  useEffect(() => () => qqPopup.current?.dispose(), [])
  const mountedOwner = useRef(currentAccountID())
  const generation = useRef(0),
    inflight = useRef(false),
    controller = useRef<AbortController | null>(null)
  useEffect(() => {
    let active = true
    if (methods.email && !binding)
      getRegistrationConfig()
        .then((v) => {
          if (active) setCaptcha(v)
        })
        .catch(() => {
          if (active) setCaptcha(null)
        })
    return () => {
      active = false
      generation.current++
      controller.current?.abort()
    }
  }, [methods.email, binding])
  useEffect(() => {
    if (cooldown <= 0) return
    const timer = setTimeout(() => setCooldown((v) => Math.max(0, v - 1)), 1000)
    return () => clearTimeout(timer)
  }, [cooldown])
  const send = async () => {
    if (inflight.current) return
    if (binding && currentAccountID() !== mountedOwner.current) {
      setError('账号已切换，请刷新页面后重试')
      return
    }
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim())) {
      setError('请填写有效邮箱')
      return
    }
    const owner = currentAccountID(),
      run = ++generation.current
    inflight.current = true
    setBusy(true)
    setActivity('sending')
    setError('')
    const active = () =>
      generation.current === run && currentAccountID() === owner
    try {
      controller.current = new AbortController()
      const answer = binding
        ? ''
        : captcha?.provider === 'tencent'
          ? await verifyTencentCaptcha(
              captcha.site_key,
              controller.current.signal,
            )
          : proof
      if (!active()) return
      const result = await requestEmailCode(email.trim(), answer, binding)
      if (active()) {
        setChallenge(result.challenge_id)
        setSent(true)
        setCode('')
        setCooldown(Math.max(1, Math.min(300, result.retry_after || 60)))
      }
    } catch (e) {
      if (active()) setError(authErrorMessage(e, '验证码发送失败，请稍后重试'))
    } finally {
      if (generation.current === run) {
        inflight.current = false
        setBusy(false)
        setActivity(null)
        setProof('')
        setAttempt((v) => v + 1)
      }
    }
  }
  const verify = async (e: React.FormEvent) => {
    e.preventDefault()
    if (inflight.current || !challenge || !/^\d{6}$/.test(code)) return
    if (binding && currentAccountID() !== mountedOwner.current) {
      setError('账号已切换，请刷新页面后重试')
      return
    }
    const owner = currentAccountID(),
      run = ++generation.current
    inflight.current = true
    setBusy(true)
    setActivity('verifying')
    setError('')
    try {
      const result = await verifyEmailCode(challenge, code, remember, binding)
      if (generation.current !== run || currentAccountID() !== owner) return
      if (binding) {
        if (!('bound' in result) || !result.bound)
          throw Error('绑定结果无效，请重试')
        onBound?.()
      } else {
        if (!('token' in result)) throw Error('登录结果无效，请重试')
        persistAccountSession(result)
        if (result.is_new_user === true) emitFunnel('register_success')
        onSuccess?.(result.user)
      }
    } catch (e) {
      if (generation.current === run && currentAccountID() === owner)
        setError(authErrorMessage(e, binding ? '暂时无法绑定邮箱，请稍后重试' : '验证码无效或已过期，请重试'))
    } finally {
      if (generation.current === run) {
        inflight.current = false
        setBusy(false)
        setActivity(null)
      }
    }
  }
  const oauth = async (provider: AccountProvider) => {
    if (inflight.current) return
    if (binding && currentAccountID() !== mountedOwner.current) {
      setError('账号已切换，请刷新页面后重试')
      return
    }
    const run = ++generation.current
    inflight.current = true
    setBusy(true)
    setActivity('oauth')
    setError('')
    try {
      if (provider === 'qq') {
        qqPopup.current?.dispose()
        qqPopup.current = createQQOAuthPopup(() => {
          if (generation.current === run) window.location.assign(safeAccountReturn(returnTo))
        })
      }
      const popup = provider === 'qq' ? qqPopup.current : null
      const url = await startAccountOAuth(provider, returnTo, remember, binding)
      if (generation.current !== run) { popup?.dispose(); return }
      if (popup) popup.navigate(url)
      else window.location.assign(url)
    } catch (e) {
      if (provider === 'qq') qqPopup.current?.dispose()
      if (generation.current === run)
        setError(e instanceof QQPopupError ? e.message : authErrorMessage(e, '第三方登录暂时不可用，请重试'))
    } finally {
      if (generation.current === run) {
        inflight.current = false
        setBusy(false)
        setActivity(null)
      }
    }
  }
  const emailReady =
    binding ||
    Boolean(
      captcha?.available &&
      captcha.site_key &&
      (captcha.provider === 'tencent' || proof),
    )
  return (
    <section
      className="verified-account-access"
      aria-label={binding ? '绑定登录方式' : mode === 'register' ? '验证注册' : '验证登录'}
    >
      {primaryForm ?? <>
      {methods.email && (
        <form onSubmit={verify}>
          <label htmlFor="verified-email">邮箱</label>
          <input
            id="verified-email"
            type="email"
            autoComplete="email"
            inputMode="email"
            value={email}
            disabled={busy}
            onChange={(e) => {
              generation.current++
              setEmail(e.target.value)
              setChallenge('')
              setCode('')
              setSent(false)
              setCooldown(0)
              setError('')
            }}
          />
          <div
            style={{ display: 'flex', gap: 8, alignItems: 'end', marginTop: 16 }}
          >
            <div style={{ flex: 1, minWidth: 0 }}>
              <label htmlFor="verified-code">邮箱验证码</label>
              <input
                id="verified-code"
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                maxLength={6}
                value={code}
                disabled={busy}
                onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))}
              />
            </div>
            <button
              type="button"
              className="secondary"
              disabled={busy || cooldown > 0 || !emailReady}
              onClick={() => void send()}
            >
              {activity === 'sending' ? '发送中…' : cooldown > 0 ? `${cooldown} 秒后重发` : '发送验证码'}
            </button>
          </div>
          {captcha?.provider === 'turnstile' && !binding && (
            <RegistrationChallenge
              key={attempt}
              siteKey={captcha.site_key}
              onVerify={setProof}
            />
          )}
          {sent && (
            <p role="status" className="text-sm">
              验证码已发送，请检查收件箱和垃圾邮件。
            </p>
          )}
          {!binding && (
            <label className="account-remember">
              <input type="checkbox" checked={remember} disabled={busy} onChange={e => setRemember(e.target.checked)} />
              记住此设备 90 天
            </label>
          )}
          <button
            type="submit"
            style={{ width: '100%' }}
            disabled={busy || !challenge || !/^\d{6}$/.test(code)}
          >
            {activity === 'verifying'
              ? '验证中…'
              : binding
                ? '验证并绑定'
                : mode === 'register'
                  ? '验证并注册'
                  : '验证并登录'}
          </button>
        </form>
      )}
      {!binding && !methods.email && (
        <label className="account-remember">
          <input type="checkbox" checked={remember} disabled={busy} onChange={e => setRemember(e.target.checked)} />
          记住此设备 90 天
        </label>
      )}
      </>}
      {children}
      {(['google', 'github', 'qq', 'apple'] as const).some(provider => methods[provider]) && (
        <div className={binding ? 'account-provider-bindings' : 'account-provider-logins'}>
          {!binding && <div className="account-provider-divider">{mode === 'register' ? '其他注册方式' : '其他登录方式'}</div>}
          <div className="account-provider-buttons" role="group" aria-label={binding ? '第三方账号绑定' : mode === 'register' ? '第三方注册' : '第三方登录'}>
            {(['google', 'github', 'qq', 'apple'] as const).filter(provider => methods[provider]).map(provider => {
              const name = { google: 'Google', github: 'GitHub', qq: 'QQ', apple: 'Apple' }[provider]
              const label = binding ? `绑定 ${name}` : provider === 'qq' ? 'QQ登录' : `使用 ${name} 继续`
              return (
                <button
                  key={provider}
                  type="button"
                  className={`secondary${binding ? '' : provider === 'qq' ? ' account-provider-qq' : ' account-provider-icon'}`}
                  aria-label={label}
                  title={label}
                  disabled={busy}
                  onClick={() => void oauth(provider)}
                >
                  <AccountProviderIcon provider={provider} />
                  {(binding || provider === 'qq') && <span>{label}</span>}
                </button>
              )
            })}
          </div>
          {methods.qq && methods.qq_review_pending && (
            <p className="account-provider-review">QQ 登录审核中，目前仅支持开发者或调试账号。</p>
          )}
        </div>
      )}
      {!methods.email && !methods.google && !methods.github && !methods.qq && !methods.apple && (
        <p className="text-muted">{mode === 'register' ? '验证注册' : binding ? '绑定登录方式' : '验证登录'}暂时不可用，请稍后再试。</p>
      )}
      {error && (
        <p
          role="alert"
          className="text-sm"
          style={{ color: 'var(--danger,#b91c1c)' }}
        >
          {error}
        </p>
      )}
    </section>
  )
}
