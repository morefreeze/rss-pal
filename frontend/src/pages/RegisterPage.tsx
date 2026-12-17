import { emitFunnel, rememberFunnelEntry } from '../utils/funnel'
import { useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate, Link } from 'react-router-dom'
import { getRegistrationConfig, register } from '../api/client'
import { authSearch, parseAuthIntent, postAuthURL, type AuthIntent } from '../utils/authIntent'
import { readPendingTryArticle } from '../utils/tryArticleHandoff'

import { verifyTencentCaptcha } from '../utils/tencentCaptcha'
import RegistrationChallenge from '../components/RegistrationChallenge'
import VerifiedAccountAccess from '../components/VerifiedAccountAccess'
import { getAuthMethods, type AuthMethods } from '../api/accountAuth'
import { authErrorMessage } from '../utils/authError'
import FeedbackModal from '../components/FeedbackModal'
import './LoginPage.css'

interface RegisterPageProps {
  onLogin: (user: any) => void
}

export default function RegisterPage({ onLogin }: RegisterPageProps) {
  const [feedbackOpen, setFeedbackOpen] = useState(false)
  const navigate = useNavigate()
  const location = useLocation()
  useEffect(() => { rememberFunnelEntry(location.pathname, location.search) }, [location.pathname, location.search])
  const parsedIntent = parseAuthIntent(location.search)
  const pendingTryURL = parsedIntent.kind === 'use' ? readPendingTryArticle() : null
  const intent: AuthIntent = pendingTryURL
    ? { ...parsedIntent, kind: 'capture', returnTo: '/capture', source: pendingTryURL }
    : parsedIntent
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [siteKey, setSiteKey] = useState('')
  const [provider, setProvider] = useState('turnstile')
  const challengeController = useRef<AbortController | null>(null)
  const inFlight = useRef(false)
  useEffect(() => () => { challengeController.current?.abort() }, [])
  const [proof, setProof] = useState('')
  const [challengeAttempt, setChallengeAttempt] = useState(0)
  const [methods, setMethods] = useState<AuthMethods | null>(null)
  useEffect(() => {
    let active = true
    getAuthMethods().then(value => { if (active) setMethods(value) }).catch(() => {})
    return () => { active = false }
  }, [])
  useEffect(() => {
    let disposed = false
    getRegistrationConfig().then(config => {
      if (disposed) return
      if (config.available && config.site_key && (!config.provider || ['tencent','turnstile'].includes(config.provider))) { setSiteKey(config.site_key); setProvider(config.provider || 'turnstile') }
      else setError('注册验证暂时不可用，请稍后重试')
    }).catch(() => { if (!disposed) setError('注册验证暂时不可用，请稍后重试') })
    return () => { disposed = true }
  }, [])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')

    if (!username.trim() || [...username].length > 64) {
      setError('请填写用户名，最多 64 个字符')
      return
    }
    if (!intent.shareRef && (!code.trim() || [...code].length > 32)) {
      setError('请填写有效邀请码，最多 32 个字符')
      return
    }
    if (new TextEncoder().encode(password).length > 72) {
      setError('密码不能超过 72 字节')
      return
    }
    if ([...password].length < 6) {
      setError('密码至少 6 位')
      return
    }

    if (!siteKey || (provider !== 'tencent' && !proof) || inFlight.current) return
    inFlight.current = true
    setSubmitting(true)

    try {
      challengeController.current = new AbortController()
      const response = provider === 'tencent' ? await verifyTencentCaptcha(siteKey, challengeController.current.signal) : proof
      if (challengeController.current.signal.aborted) return
      const data = intent.shareRef
        ? await register(username, password, '', response, intent.shareRef)
        : await register(username, password, code, response)
      emitFunnel('register_success')
      onLogin(data.user)
      navigate(postAuthURL(intent), { replace: true })
    } catch (err: any) {
      setError(authErrorMessage(err, err instanceof Error ? err.message : '注册失败'))
    } finally {
      inFlight.current = false
      setProof('')
      setChallengeAttempt(value => value + 1)
      setSubmitting(false)
    }
  }

  return (
    <main className="login-page">
      <div className="login-shell">
        <header className="login-heading">
          <div className="login-brand"><img src="/favicon.svg" width={32} height={32} alt="" /><span>RSS Pal</span></div>
          <h1>注册 RSS Pal</h1>
          <p>{methods?.public_registration
            ? methods.email ? '输入邮箱后先完成安全验证，再查收 6 位邮箱验证码，无需邀请码。' : '选择下方任一方式完成验证，即可注册，无需邀请码。'
            : intent.shareRef ? '接受朋友的分享邀请，开启你的个人阅读台。' : '用邀请码开启你的个人阅读台。'}</p>
        </header>
        {methods?.public_registration ? <VerifiedAccountAccess
          methods={methods} mode="register" returnTo={postAuthURL(intent)}
          onSuccess={user => { onLogin(user); navigate(postAuthURL(intent), { replace: true }) }}
        /> : (
          <form className="login-password-form" onSubmit={handleSubmit}>
            {intent.shareRef ? <div className="mb-2 text-sm">
              <p>通过分享邀请注册，无需另填邀请码</p>
              <Link to={`/register${authSearch({...intent, shareRef: undefined})}`}>改用邀请码</Link>
            </div> : <div className="mb-2">
              <label htmlFor="register-invite">邀请码</label>
              <input
                id="register-invite"
                type="text"
                placeholder="邀请码"
                value={code}
                onChange={e => setCode(e.target.value)}
                disabled={submitting}
              />
            </div>}
            <div className="mb-2">
              <label htmlFor="register-username">用户名</label>
              <input
                type="text"
                id="register-username"
                placeholder="用户名"
                value={username}
                onChange={e => setUsername(e.target.value)}
                autoComplete="username"
                disabled={submitting}
              />
            </div>
            <div className="mb-2">
              <label htmlFor="register-password">密码（至少 6 位）</label>
              <input
                type="password"
                id="register-password"
                placeholder="密码（至少 6 位）"
                value={password}
                onChange={e => setPassword(e.target.value)}
                autoComplete="new-password"
                disabled={submitting}
              />
            </div>
            {siteKey && provider === 'turnstile' && <RegistrationChallenge key={challengeAttempt} siteKey={siteKey} onVerify={setProof} />}
            {error && <div role="alert" className="text-sm mb-2" style={{ color: 'red' }}>{error}</div>}
            <button type="submit" style={{ width: '100%' }} disabled={submitting || !siteKey || (provider !== 'tencent' && !proof)}>
              {submitting ? '验证并注册中...' : '注册'}
            </button>
          </form>
        )}
        <footer className="login-footer">
          <button type="button" className="btn-ghost" onClick={() => setFeedbackOpen(true)}>意见反馈</button>
          <p><Link to={`/login${authSearch(intent)}`}>已有账号？登录</Link></p>
          <Link className="login-about" to="/">了解 RSS Pal</Link>
          <a className="login-privacy" href="/privacy.html" target="_blank" rel="noopener noreferrer">隐私政策</a>
        </footer>
      </div>
      <FeedbackModal open={feedbackOpen} onClose={() => setFeedbackOpen(false)} anonymous />
    </main>
  )
}
