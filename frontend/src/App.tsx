import InvalidShareState from "./components/InvalidShareState"
import { BrowserRouter, Routes, Route, Navigate, useLocation } from 'react-router-dom'
import { useState, useEffect } from 'react'
import { isLoggedIn, getMe, getUser } from './api/client'
import { clearPrivateSessionState } from './api/privateSession'
import { prepareMobilePush } from './utils/mobilePushDevice'
import { useConnectionKeepAlive } from './hooks/useConnectionKeepAlive'
import LoginPage from './pages/LoginPage'
import LandingPage from './pages/LandingPage'
import StarterPacksPage from './pages/StarterPacksPage'
import AccountAuthComplete from './pages/AccountAuthComplete'
import RegisterPage from './pages/RegisterPage'
import FeedListPage from './pages/FeedListPage'
import ArticleListPage from './pages/ArticleListPage'
import ArticlePage from './pages/ArticlePage'
import ReadingHistoryPage from './pages/ReadingHistoryPage'
import InterestsPage from './pages/InterestsPage'
import StatsPage from './pages/StatsPage'
import SettingsPage from './pages/SettingsPage'
import EnglifeIntegrationPage from './pages/EnglifeIntegrationPage'
import AdminFeedCatalogPage from './pages/AdminFeedCatalogPage'
import AdminFeedbackPage from './pages/AdminFeedbackPage'
import AdminMonitoringPage from './pages/AdminMonitoringPage'
import AdminUsersPage from './pages/AdminUsersPage'
import AdminAIPage from './pages/AdminAIPage'
import NewsletterArchivePage from './pages/NewsletterArchivePage'
import NewsletterIssuePage from './pages/NewsletterIssuePage'
import AdminNewsletterPage from './pages/admin/AdminNewsletterPage'
import SharePage from './pages/SharePage'
import WeeklyPage from './pages/WeeklyPage'
import DailyPage from './pages/DailyPage'
import BriefingRedirect from './components/BriefingRedirect'
import FeedHealthPage from './pages/FeedHealthPage'
import ClipPage from './pages/ClipPage'
import ShareCapturePage from './pages/ShareCapturePage'
import ExtensionConfigPage from './pages/ExtensionConfigPage'
import ExplorePage from './pages/ExplorePage'
import ExploreArticlePage from './pages/ExploreArticlePage'
import Layout from './components/Layout'
import { isPreviewPath } from './workspace/workspaceRoutes'
import AdminLayout from './components/AdminLayout'
import AdminStatusPage from './pages/AdminStatusPage'
import RoutePageTitle from './components/RoutePageTitle'
import SiteTraffic from './components/SiteTraffic'
import WebAnalytics from './components/WebAnalytics'
import AccountOnboarding from './components/AccountOnboarding'
import { syncAdminUmamiExclusion } from './utils/telemetry'

export interface User {
  qq_nickname?: string
  qq_avatar_url?: string
  id: number
  username: string
  is_admin: boolean
  nickname?: string
  needs_nickname?: boolean
  needs_password?: boolean
}

export const SHORT_SHARE_HOSTNAME = 'r.morefreeze.top'

export function isShortShareHostname(hostname: string): boolean {
  return hostname.toLowerCase().replace(/\.$/, '') === SHORT_SHARE_HOSTNAME
}

const invalidShareElement = (
  <InvalidShareState />
)

function ExactShortShareRoute() {
  const { pathname } = useLocation()
  if (!/^\/[0-9A-Za-z]{12}$/.test(pathname)) return invalidShareElement
  return <SharePage kind="short" />
}

export function ShortShareRoutes() {
  return (
    <Routes>
      <Route path="/:shortCode" element={<ExactShortShareRoute />} />
      <Route path="*" element={invalidShareElement} />
    </Routes>
  )
}

function RequireAuth({ user, onLogout, onUserUpdate, onboardingReady, allowPreviews }: { user: User | null; onLogout: () => void; onUserUpdate: (user: User) => void; onboardingReady: boolean; allowPreviews: boolean }) {
  const loggedIn = isLoggedIn()
  // Mounted here rather than on the article list alone: the costliest case is
  // reading one article for a few minutes, going back, then opening another —
  // by then an idle connection is long dead, so that second open pays a full
  // cross-border handshake. Covering every authenticated route keeps it warm.
  useConnectionKeepAlive(loggedIn)
  if (!loggedIn) {
    return <Navigate to="/login" replace />
  }
  return <><Layout user={user} onLogout={onLogout} allowPreviews={allowPreviews} />{user && onboardingReady && <AccountOnboarding key={user.id} user={user} onSaved={onUserUpdate} />}</>
}

export function AppRoutes({
  user,
  onLogin,
  onLogout,
  onboardingReady = true,
  checkingPreviewRole = false,
  allowPreviews = user?.is_admin === true,
}: {
  user: User | null
  onLogin: (user: User) => void
  onLogout: () => void
  onboardingReady?: boolean
  checkingPreviewRole?: boolean
  allowPreviews?: boolean
}) {
  const { pathname, search } = useLocation()
  if (checkingPreviewRole && isPreviewPath(pathname)) return null
  return (
    <Routes>
      <Route path="/" element={isLoggedIn() && new URLSearchParams(search).get('feedback') !== '1' ? <Navigate to="/articles" replace /> : <LandingPage />} />
      <Route path="/packs" element={<StarterPacksPage />} />
      <Route path="/packs/:slug" element={<StarterPacksPage />} />
      <Route path="/packs/*" element={<StarterPacksPage />} />
      <Route path="/login" element={<LoginPage onLogin={onLogin} />} />
      <Route path="/register" element={<RegisterPage onLogin={onLogin} />} />
      <Route path="/auth/complete" element={<AccountAuthComplete onLogin={onLogin} />} />
      <Route path="/newsletter" element={<NewsletterArchivePage />} />
      <Route path="/newsletter/:slug" element={<NewsletterIssuePage />} />
      <Route path="/share/:token" element={<SharePage />} />
      <Route path="/extension-config" element={<ExtensionConfigPage />} />
      <Route path="/capture" element={<ShareCapturePage />} />
      <Route element={<RequireAuth user={user} onLogout={onLogout} onUserUpdate={onLogin} onboardingReady={onboardingReady} allowPreviews={allowPreviews} />}>
        <Route path="feeds" element={<FeedListPage />} />
        <Route path="feeds/health" element={<FeedHealthPage />} />
        <Route path="articles" element={<ArticleListPage allowLegacyBriefing={allowPreviews} />} />
        <Route path="articles/:id" element={<ArticlePage />} />
        {allowPreviews && <>
          <Route path="briefing" element={<BriefingRedirect />} />
          <Route path="daily" element={<DailyPage />} />
          <Route path="weekly" element={<WeeklyPage />} />
          <Route path="explore" element={<ExplorePage />} />
          <Route path="explore/articles/:id" element={<ExploreArticlePage />} />
        </>}
        <Route path="clip" element={<ClipPage />} />
        {/* Back-compat: bookmarks of the old /saved view land on /articles
            with the 已保存 checkbox pre-ticked. ArticleListPage handles the
            query param and strips it from the URL. */}
        <Route path="saved" element={<Navigate to="/articles?saved=1" replace />} />
        <Route path="interests" element={<InterestsPage />} />
        <Route path="insights" element={<Navigate to="/interests" replace />} />
        <Route path="stats" element={<StatsPage />} />
        <Route path="history" element={<ReadingHistoryPage />} />
        <Route path="settings" element={<SettingsPage user={user} onUserUpdate={onLogin} />} />
        <Route path="admin" element={<AdminLayout user={user} />}>
          <Route index element={<Navigate to="feed-catalog" replace />} />
          <Route path="newsletter" element={<AdminNewsletterPage />} />
          <Route path="feed-catalog" element={<AdminFeedCatalogPage user={user} />} />
          <Route path="users" element={<AdminUsersPage user={user} />} />
          <Route path="monitoring" element={<AdminMonitoringPage user={user} />} />
          <Route path="feedback" element={<AdminFeedbackPage user={user} />} />
          <Route path="status" element={<AdminStatusPage />} />
          <Route path="integrations/englife" element={<EnglifeIntegrationPage user={user} />} />
          <Route path="ai" element={<AdminAIPage user={user} />} />
        </Route>
      </Route>
      <Route path="*" element={<Navigate to="/articles" replace />} />
    </Routes>
  )
}

export function MainSiteApp() {
  // Hydrate from the locally cached user so a flaky network on boot doesn't
  // log the user out — the JWT in localStorage is still valid, and the 401
  // path is already handled by the response interceptor in api/client.
  const [user, setUser] = useState<User | null>(() => (isLoggedIn() ? getUser() : null))
  const [onboardingReady, setOnboardingReady] = useState(false)
  const [checkingPreviewRole, setCheckingPreviewRole] = useState(isLoggedIn)
  const allowPreviews = onboardingReady && user?.is_admin === true

  useEffect(() => {
    if ('serviceWorker' in navigator && 'PushManager' in window) {
      void prepareMobilePush().catch(() => {})
    }
  }, [])

  useEffect(() => {
    syncAdminUmamiExclusion(user)
  }, [user])

  useEffect(() => {
    if (!isLoggedIn()) return
    const profileAtRequest = localStorage.getItem('user')
    getMe()
      .then(u => {
        const cached = getUser()
        // A slow boot request must not overwrite a later login or profile save.
        if (cached?.id !== u.id || localStorage.getItem('user') !== profileAtRequest) return
        localStorage.setItem('user', JSON.stringify(u))
        syncAdminUmamiExclusion(u)
        setUser(u)
        setOnboardingReady(true)
      })
      .catch(() => {
        // Transient errors (network, 5xx, DNS) — keep the cached session.
        // The interceptor logs out on a real 401.
      })
      .finally(() => setCheckingPreviewRole(false))
  }, [])

  const handleLogin = (updated: User) => {
    syncAdminUmamiExclusion(updated)
    setCheckingPreviewRole(false)
    setUser(updated)
    setOnboardingReady(true)
  }

  const handleLogout = () => {
    const disconnectedPush = clearPrivateSessionState()
    setUser(null)
    setOnboardingReady(false)
    void disconnectedPush.then(() => { window.location.href = '/login' })
  }

  return (
    <BrowserRouter>
      <RoutePageTitle allowPreviews={allowPreviews} />
      <SiteTraffic />
      <WebAnalytics />
      <AppRoutes user={user} onLogin={handleLogin} onLogout={handleLogout} onboardingReady={onboardingReady} checkingPreviewRole={checkingPreviewRole} allowPreviews={allowPreviews} />
    </BrowserRouter>
  )
}

function App() {
  if (isShortShareHostname(window.location.hostname)) {
    return (
      <BrowserRouter>
        <WebAnalytics />
        <ShortShareRoutes />
      </BrowserRouter>
    )
  }

  return <MainSiteApp />
}

export default App
