import { useState, useEffect } from 'react'
import { useLocation, useNavigate, Link } from 'react-router-dom'
import { login, api } from '../api/client'
import { authSearch, parseAuthIntent, postAuthURL } from '../utils/authIntent'

import VerifiedAccountAccess from '../components/VerifiedAccountAccess'
import UiIcon from '../components/UiIcon'
import { getAuthMethods, type AuthMethods } from '../api/accountAuth'
import { authErrorMessage } from '../utils/authError'
import FeedbackModal from '../components/FeedbackModal'
import './LoginPage.css'

interface LoginPageProps {
  onLogin: (user: any) => void
}

export default function LoginPage({ onLogin }: LoginPageProps) {
  const [feedbackOpen, setFeedbackOpen] = useState(false)
  const navigate = useNavigate()
  const location = useLocation()
  const intent = parseAuthIntent(location.search)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [passwordVisible, setPasswordVisible] = useState(false)
  // Default ON — most users will want this; the "log in once per device for
  // 90 days" tradeoff matches the workflow rss-pal is built for.
  const [remember, setRemember] = useState(true)
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [firstRun, setFirstRun] = useState(false)
  const [methods,setMethods]=useState<AuthMethods|null>(null)
  const [showPassword,setShowPassword]=useState(false)
  useEffect(()=>{let active=true;getAuthMethods().then(m=>{if(active)setMethods(m)}).catch(()=>{});return()=>{active=false}},[])
  const verified = Boolean(methods && (methods.email || methods.google || methods.apple || methods.github || methods.qq))

  useEffect(() => {
    api.post('/auth/init').then(() => {
      setFirstRun(true)
      setUsername('admin')
    }).catch(() => {
      // admin already exists or error, ignore
    })
  }, [])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    setSubmitting(true)

    try {
      const data = await login(username, password, remember)
      onLogin(data.user)
      navigate(postAuthURL(intent), { replace: true })
    } catch (err) {
      setError(authErrorMessage(err, '账号或密码错误'))
    } finally {
      setSubmitting(false)
    }
  }

  const passwordForm = (
      <form id="password-login" className="login-password-form" onSubmit={handleSubmit}>
        <label htmlFor="login-username">用户名或邮箱</label>
        <input id="login-username" placeholder="用户名或邮箱" type="text" value={username} onChange={e => setUsername(e.target.value)} autoComplete="username" disabled={submitting} />
        <label htmlFor="login-password">密码</label>
        <div className="login-password-field">
          <input id="login-password" placeholder="密码" type={passwordVisible ? 'text' : 'password'} value={password} onChange={e => setPassword(e.target.value)} autoComplete="current-password" disabled={submitting} />
          <button
            type="button"
            aria-label={passwordVisible ? '隐藏密码' : '查看密码'}
            aria-controls="login-password"
            onClick={() => setPasswordVisible(visible => !visible)}
          >
            <UiIcon name={passwordVisible ? 'eyeOff' : 'eye'} />
          </button>
        </div>
        <label className="account-remember">
          <input type="checkbox" checked={remember} onChange={e => setRemember(e.target.checked)} disabled={submitting} />
          <span>记住此设备 90 天</span>
        </label>
        {firstRun && <p className="login-notice">首次使用，已自动创建管理员账号。用户名：admin，请使用管理员配置的密码登录</p>}
        {error && <p role="alert" className="login-error">{error}</p>}
        <button type="submit" disabled={submitting}>{submitting ? '登录中...' : '登录'}</button>
      </form>
  )

  return (
    <main className="login-page">
      <div className="login-shell">
        <header className="login-heading">
          <div className="login-brand"><img src="/favicon.svg" width={32} height={32} alt="" /><span>RSS Pal</span></div>
          <h1>登录 RSS Pal</h1>
          <p>继续阅读你关心的内容。</p>
        </header>
        {verified && methods ? <VerifiedAccountAccess
          methods={methods} mode="login" returnTo={postAuthURL(intent)}
          primaryForm={showPassword ? passwordForm : undefined}
          rememberSession={{ value: remember, onChange: setRemember }}
          onSuccess={user => { onLogin(user); navigate(postAuthURL(intent), { replace: true }) }}
        >
          <button type="button" className="login-text-action" aria-expanded={showPassword} aria-controls="password-login" onClick={() => {
            setPasswordVisible(false)
            setShowPassword(value => !value)
          }}>
            {showPassword ? methods.email ? '使用邮箱验证码登录' : '使用第三方登录' : '使用账号密码登录'}
          </button>
        </VerifiedAccountAccess> : passwordForm}
        <footer className="login-footer">
          <button type="button" className="btn-ghost" onClick={() => setFeedbackOpen(true)}>意见反馈</button>
          <p>还没有账号？ <Link className="login-register-link" to={`/register${authSearch(intent)}`}>{methods?.public_registration ? '免费注册' : intent.shareRef ? '通过分享邀请注册' : '使用邀请码注册'}</Link></p>
          <Link className="login-about" to="/">了解 RSS Pal</Link>
          <a className="login-privacy" href="/privacy.html" target="_blank" rel="noopener noreferrer">隐私政策</a>
        </footer>
      </div>
      <FeedbackModal open={feedbackOpen} onClose={() => setFeedbackOpen(false)} anonymous />
    </main>
  )
}
