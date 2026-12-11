import { useEffect, useId, useRef, useState } from 'react'
import { getAdminUsersOverview, listAdminUsers, type AdminUsersDailyPoint, type AdminUsersDays, type AdminUsersList, type AdminUsersListParams, type AdminUsersOverview, type AdminUsersSegment, type AdminUsersSort } from '../api/adminUsers'
import AccountProviderIcon from '../components/AccountProviderIcon'
import UiIcon from '../components/UiIcon'
import './AdminUsersPage.css'

const segments: [AdminUsersSegment, string][] = [['all', '全部'], ['active_7d', '近7天活跃'], ['inactive_30d', '30天未活跃'], ['subscribed', '已订阅'], ['no_feeds', '未订阅']]
const PAGE_SIZE = 20
const initialFilters: AdminUsersListParams = { q: '', segment: 'all', exclude_admins: false, sort: 'created_desc', limit: PAGE_SIZE, offset: 0 }
const number = (value: number) => value.toLocaleString('zh-CN')
const percent = (value: number, total: number) => total > 0 ? `${(100 * value / total).toFixed(1)}%` : '—'
const width = (value: number, total: number) => total > 0 ? `${Math.min(100, Math.max(0, 100 * value / total))}%` : '0%'
const when = (value: string | null) => value && Number.isFinite(Date.parse(value)) ? new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) : '—'
const relative = (value: string) => {
  const minutes = Math.max(0, Math.floor((Date.now() - Date.parse(value)) / 60000))
  if (!Number.isFinite(minutes)) return '—'
  if (minutes < 1) return '刚刚'
  if (minutes < 60) return `${minutes} 分钟前`
  if (minutes < 1440) return `${Math.floor(minutes / 60)} 小时前`
  return `${Math.floor(minutes / 1440)} 天前`
}
const errorMessage = (cause: unknown, fallback: string) => {
  const response = (cause as { response?: { status?: number; data?: { error?: string } } })?.response
  return response?.status === 403 ? '权限不足，仅管理员可访问用户数据' : response?.data?.error || fallback
}

function ProviderBadge({ provider }: { provider: string }) {
  const labels: Record<string, string> = { email: '邮箱', password_only: '纯密码', qq: 'QQ', github: 'GitHub', google: 'Google', apple: 'Apple' }
  return <span className="users-provider">
    {provider === 'qq' || provider === 'github' || provider === 'google' || provider === 'apple' ? <AccountProviderIcon provider={provider} /> : <UiIcon name="user" />}
    {labels[provider] || provider}
  </span>
}

function DailyTrend({ points }: { points: AdminUsersDailyPoint[] }) {
  const [metric, setMetric] = useState<'new_users' | 'active_users'>('new_users')
  const [activeDay, setActiveDay] = useState<string>()
  const [tabDay, setTabDay] = useState<string>()
  const tooltipId = useId()
  const bars = useRef(new Map<string, HTMLButtonElement>())
  const selected = points.findIndex(point => point.day === activeDay)
  const tabIndex = Math.max(0, points.findIndex(point => point.day === tabDay))
  const active = points[selected]
  const max = Math.max(1, ...points.map(point => point[metric]))
  const newTotal = points.reduce((sum, point) => sum + point.new_users, 0)
  const activeTotal = points.reduce((sum, point) => sum + point.active_users, 0)
  const peak = points.reduce<AdminUsersDailyPoint | undefined>((best, point) => !best || point[metric] > best[metric] ? point : best, undefined)
  return <section className="users-panel" aria-labelledby="users-trend-title">
    <div className="users-section-heading"><h2 id="users-trend-title">每日趋势</h2><div className="users-switch" aria-label="趋势指标">
      <button aria-pressed={metric === 'new_users'} onClick={() => { setMetric('new_users'); setActiveDay(undefined) }}>每日新增</button>
      <button aria-pressed={metric === 'active_users'} onClick={() => { setMetric('active_users'); setActiveDay(undefined) }}>每日活跃 (DAU)</button>
    </div></div>
    <dl className="users-window-stats">
      <div><dt>区间累计新增</dt><dd>{number(newTotal)}</dd></div>
      <div><dt>日均新增</dt><dd>{points.length ? (newTotal / points.length).toFixed(1) : '—'}</dd></div>
      <div><dt>日均活跃</dt><dd>{points.length ? (activeTotal / points.length).toFixed(1) : '—'}</dd></div>
      <div><dt>峰值日 · {metric === 'new_users' ? '新增' : '活跃'}</dt><dd>{peak ? `${peak.day} · ${number(peak[metric])}` : '—'}</dd></div>
    </dl>
    {points.length ? <div className="users-chart-viewport">
      <div className="users-chart-scroll" tabIndex={0} aria-label="趋势图横向滚动区域">
      <div className={`users-chart-canvas${points.length > 30 ? ' users-chart-dense' : ''}`}>
        <div className="users-chart" role="group" aria-label="每日用户趋势" onPointerLeave={event => {
          if (!event.currentTarget.contains(document.activeElement)) setActiveDay(undefined)
        }}>
          {points.map((point, index) => <button key={point.day} type="button" className="users-bar"
            ref={element => { if (element) bars.current.set(point.day, element); else bars.current.delete(point.day) }}
            tabIndex={index === tabIndex ? 0 : -1}
            aria-label={`${point.day}，每日新增 ${point.new_users}，每日活跃 ${point.active_users}`}
            aria-describedby={index === selected ? tooltipId : undefined}
            onPointerEnter={() => setActiveDay(point.day)} onClick={() => setActiveDay(point.day)}
            onFocus={() => { setTabDay(point.day); setActiveDay(point.day) }} onBlur={() => setActiveDay(undefined)}
            onKeyDown={event => {
              if (event.key === 'Escape') { event.stopPropagation(); setActiveDay(undefined) }
              if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
                event.preventDefault()
                const next = points[index + (event.key === 'ArrowLeft' ? -1 : 1)]
                if (next) bars.current.get(next.day)?.focus()
              }
            }}><span aria-hidden="true" style={{ height: `${100 * point[metric] / max}%` }} />
          </button>)}
        </div>
        <div className="users-chart-axis" aria-hidden="true"><span>{points[0].day}</span>{points.length > 2 && <span>{points[Math.floor(points.length / 2)].day}</span>}{points.length > 1 && <span>{points[points.length - 1].day}</span>}</div>
      </div>
      </div>
      {/* Keep the overlay outside the scrollport, centered within the visible viewport. */}
      {active && <div id={tooltipId} role="tooltip" className="users-tooltip">
        <strong>{active.day}</strong><dl>
          <div><dt>每日新增</dt><dd>{number(active.new_users)}</dd></div>
          <div><dt>累计用户</dt><dd>{number(active.cumulative_users)}</dd></div>
          <div><dt>每日活跃</dt><dd>{number(active.active_users)}</dd></div>
        </dl>
      </div>}
    </div> : <p className="users-empty">暂无每日趋势数据</p>}
    <details><summary>查看每日趋势明细</summary><div className="users-table-scroll"><table>
      <caption className="users-sr-only">每日趋势明细</caption><thead><tr>{['日期', '每日新增', '累计用户', '每日活跃'].map(label => <th scope="col" key={label}>{label}</th>)}</tr></thead>
      <tbody>{points.map(point => <tr key={point.day}><td>{point.day}</td><td>{number(point.new_users)}</td><td>{number(point.cumulative_users)}</td><td>{number(point.active_users)}</td></tr>)}</tbody>
    </table></div></details>
  </section>
}

function Overview({ data }: { data: AdminUsersOverview }) {
  const { summary: s, retention: r, adoption: a } = data
  const delta = s.new_prev_7d === 0 ? (s.new_7d === 0 ? '0%' : `+${s.new_7d}（前7天为0）`) : `${s.new_7d >= s.new_prev_7d ? '+' : ''}${(100 * (s.new_7d - s.new_prev_7d) / s.new_prev_7d).toFixed(1)}%`
  const kpis: [string, number, string][] = [
    ['累计用户', s.scoped_users, `全站 ${number(s.total_users)} · 普通 ${number(s.regular_users)} · 管理员 ${number(s.admin_users)}`],
    ['今日新增', s.new_today, `昨日新增 ${number(s.new_yesterday)}`],
    ['近 7 天新增', s.new_7d, `较前 7 天 ${delta} · 近 30 天新增 ${number(s.new_30d)}`],
    ['今日活跃 (DAU)', s.dau, `占当前范围 ${percent(s.dau, s.scoped_users)}`],
    ['近 7 天活跃 (WAU)', s.wau, `占当前范围 ${percent(s.wau, s.scoped_users)}`],
    ['近 30 天活跃 (MAU)', s.mau, `黏性 DAU/MAU ${percent(s.dau, s.mau)}`],
  ]
  const retention: [string, number, number][] = [['次日留存 D1', r.d1_retained, r.d1_eligible], ['7日内回访 W1', r.w1_retained, r.w1_eligible], ['第7日留存 D7', r.d7_retained, r.d7_eligible]]
  const adoption: [string, string][] = [['个人订阅源总数', number(a.total_personal_feeds)], ['活跃订阅源', number(a.active_personal_feeds)], ['人均订阅源', s.scoped_users ? (a.total_personal_feeds / s.scoped_users).toFixed(1) : '—'], ['邀请码注册', number(a.invite_code_users)], ['分享用户', number(a.share_users)], ['移动推送用户', number(a.mobile_push_users)]]
  return <>
    <dl className="users-kpis">{kpis.map(([label, value, note]) => <div key={label} className="users-kpi"><dt>{label}</dt><dd>{number(value)}</dd><small>{note}</small></div>)}</dl>
    <DailyTrend points={data.daily_series} />
    <div className="users-insights">
      <section className="users-panel" aria-labelledby="users-retention-title"><h2 id="users-retention-title">留存与生命周期里程碑</h2>
        <p className="users-muted">近 {r.cohort_window_days} 天成熟注册队列，不含尚未结束的目标日</p>
        <dl className="users-retention">{retention.map(([label, retained, eligible]) => <div key={label}><dt>{label}</dt><dd>{percent(retained, eligible)}</dd><small>{number(retained)}/{number(eligible)}{eligible > 0 && eligible < 10 && <span className="users-badge">样本较小</span>}</small></div>)}</dl>
        <h3>用户生命周期里程碑</h3><p className="users-muted">独立指标，均以当前范围用户为分母</p>
        <div className="users-progress-list">{data.milestones.map(milestone => <div key={milestone.key}>
          <div className="users-progress-label"><span>{milestone.label}</span><span>{number(milestone.users)} · {percent(milestone.users, s.scoped_users)}</span></div>
          <div className="users-progress-track" aria-hidden="true"><span style={{ width: width(milestone.users, s.scoped_users) }} /></div>
        </div>)}</div>
      </section>
      <section className="users-panel" aria-labelledby="users-identity-title"><h2 id="users-identity-title">账号结构与核心使用</h2>
        <p className="users-muted">占当前范围用户比例；多方式绑定可重叠</p>
        <div className="users-progress-list">{data.identity_breakdown.length ? data.identity_breakdown.map(identity => <div key={identity.provider}>
          <div className="users-progress-label"><ProviderBadge provider={identity.provider} /><span>{number(identity.users)} · {percent(identity.users, s.scoped_users)}</span></div>
          <div className="users-progress-track" aria-hidden="true"><span style={{ width: width(identity.users, s.scoped_users) }} /></div>
        </div>) : <p className="users-muted">暂无账号结构数据</p>}</div>
        <h3>核心使用</h3><dl className="users-adoption">{adoption.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
      </section>
    </div>
  </>
}

export default function AdminUsersPage({ user }: { user?: { is_admin: boolean; id?: number } | null }) {
  const isAdmin = user?.is_admin === true
  const [days, setDays] = useState<AdminUsersDays>(30)
  const [filters, setFilters] = useState<AdminUsersListParams>(initialFilters)
  const [search, setSearch] = useState('')
  const [overview, setOverview] = useState<AdminUsersOverview | null>(null)
  const [directory, setDirectory] = useState<AdminUsersList | null>(null)
  const [overviewLoading, setOverviewLoading] = useState(false)
  const [listLoading, setListLoading] = useState(false)
  const [overviewError, setOverviewError] = useState('')
  const [listError, setListError] = useState('')
  const [overviewRevision, setOverviewRevision] = useState(0)
  const [listRevision, setListRevision] = useState(0)
  const overviewGeneration = useRef(0)
  const listGeneration = useRef(0)

  useEffect(() => {
    if (!isAdmin) return
    const controller = new AbortController()
    const generation = ++overviewGeneration.current
    setOverviewLoading(true); setOverviewError(''); setOverview(null)
    getAdminUsersOverview({ days, exclude_admins: filters.exclude_admins }, controller.signal).then(result => {
      if (!controller.signal.aborted && generation === overviewGeneration.current) setOverview(result)
    }).catch(cause => {
      if (!controller.signal.aborted && generation === overviewGeneration.current) setOverviewError(errorMessage(cause, '加载用户概览失败，请稍后重试'))
    }).finally(() => {
      if (!controller.signal.aborted && generation === overviewGeneration.current) setOverviewLoading(false)
    })
    return () => controller.abort()
  }, [isAdmin, user?.id, days, filters.exclude_admins, overviewRevision])

  useEffect(() => {
    if (!isAdmin) return
    const controller = new AbortController()
    const generation = ++listGeneration.current
    setListLoading(true); setListError(''); setDirectory(null)
    listAdminUsers(filters, controller.signal).then(result => {
      if (controller.signal.aborted || generation !== listGeneration.current) return
      if (result.offset > 0 && result.offset >= result.total) {
        const offset = result.total === 0 ? 0 : Math.floor((result.total - 1) / PAGE_SIZE) * PAGE_SIZE
        setFilters(current => ({ ...current, offset }))
        return
      }
      setDirectory(result)
    }).catch(cause => {
      if (!controller.signal.aborted && generation === listGeneration.current) setListError(errorMessage(cause, '加载用户列表失败，请稍后重试'))
    }).finally(() => {
      if (!controller.signal.aborted && generation === listGeneration.current) setListLoading(false)
    })
    return () => controller.abort()
  }, [isAdmin, user?.id, filters, listRevision])

  useEffect(() => {
    if (!isAdmin || search.trim() === filters.q) return
    const timer = window.setTimeout(() => setFilters(current => ({ ...current, q: search.trim(), offset: 0 })), 300)
    return () => window.clearTimeout(timer)
  }, [isAdmin, search, filters.q])

  if (!isAdmin) return <div className="card">仅管理员可访问用户数据</div>
  const applyFilter = (patch: Partial<AdminUsersListParams>) => setFilters(current => ({ ...current, ...patch, offset: 0 }))
  const resetFilters = () => { setSearch(''); setFilters(initialFilters) }
  const filtered = !!filters.q || filters.segment !== 'all' || filters.exclude_admins
  return <div className="admin-users" data-ui>
    <header className="users-heading"><div><h1>用户数据总览</h1><p className="users-muted">{overview ? `数据生成于 ${when(overview.generated_at)}` : '等待生成用户概览'} <span className="users-badge">北京时间 (UTC+8)</span></p></div>
      <button className="secondary" onClick={() => { setOverviewRevision(value => value + 1); setListRevision(value => value + 1) }}><UiIcon name="refresh" /> 刷新</button>
    </header>
    <div className="users-toolbar"><div className="users-switch" aria-label="时间范围">{([7, 30, 90] as const).map(value => <button key={value} aria-pressed={days === value} onClick={() => setDays(value)}>近 {value} 天</button>)}</div>
      <label className="users-check"><input type="checkbox" checked={filters.exclude_admins} onChange={event => applyFilter({ exclude_admins: event.target.checked })} />排除管理员</label>
      <a href="/admin/monitoring" className="users-monitoring-link">查看站外流量与转化漏斗 <span aria-hidden="true">→</span></a>
    </div>
    <section aria-label="用户概览" aria-busy={overviewLoading}>
      {overviewLoading && <p role="status" className="users-loading">正在加载用户概览…</p>}
      {overviewError && <div role="alert" className="users-error">{overviewError}<button className="secondary" onClick={() => setOverviewRevision(value => value + 1)}>重试</button></div>}
      {overview && <Overview data={overview} />}
    </section>
    <section className="users-panel users-directory" aria-labelledby="users-directory-title" aria-busy={listLoading}>
      <div className="users-section-heading"><h2 id="users-directory-title">用户明细</h2><label className="users-sort">排序 <select aria-label="用户排序" value={filters.sort} onChange={event => applyFilter({ sort: event.target.value as AdminUsersSort })}>
        <option value="created_desc">最新注册</option><option value="last_active_desc">最近活跃</option><option value="feeds_desc">订阅最多</option>
      </select></label></div>
      <input className="users-search" type="search" aria-label="搜索用户" placeholder="搜索用户名、昵称或 ID" maxLength={64} value={search} onChange={event => setSearch(event.target.value)} />
      <div className="users-switch users-segments" aria-label="用户分组">{segments.map(([value, label]) => <button key={value} aria-pressed={filters.segment === value} onClick={() => applyFilter({ segment: value })}>{label}</button>)}</div>
      {listLoading && <p role="status" className="users-loading">正在加载用户列表…</p>}
      {listError && <div role="alert" className="users-error">{listError}<button className="secondary" onClick={() => setListRevision(value => value + 1)}>重试</button></div>}
      {directory && <>
        {directory.items.length ? <div className="users-table-scroll"><table>
          <caption className="users-sr-only">用户明细列表</caption><thead><tr>{['ID', '用户', '登录方式', '注册时间', '最近活跃', '订阅源', '阅读记录'].map(label => <th scope="col" key={label}>{label}</th>)}</tr></thead>
          <tbody>{directory.items.map(item => <tr key={item.id}>
            <td>{item.id}</td><td><strong>{item.display_name || item.username}</strong>{item.is_admin && <span className="users-badge">管理员</span>}<span className="users-username">@{item.username}</span></td>
            <td><div className="users-providers">{item.providers.length ? item.providers.map(provider => <ProviderBadge key={provider} provider={provider} />) : <ProviderBadge provider="password_only" />}</div></td>
            <td>{when(item.created_at)}</td><td>{item.last_active_at ? <time dateTime={item.last_active_at} title={when(item.last_active_at)}>{relative(item.last_active_at)}</time> : <span className="users-muted">暂无记录</span>}</td>
            <td>{number(item.active_feed_count)} / {number(item.feed_count)}</td><td>{number(item.read_count)}</td>
          </tr>)}</tbody>
        </table></div> : <div className="users-empty"><p>{filtered ? '当前筛选条件下无匹配用户' : '暂无用户'}</p>{filtered && <button className="secondary" onClick={resetFilters}>重置筛选</button>}</div>}
        <div className="users-pagination"><span>{directory.items.length ? `第 ${directory.offset + 1}–${directory.offset + directory.items.length} 条，共 ${number(directory.total)} 位用户` : `共 ${number(directory.total)} 位用户`}</span><div>
          <button className="secondary" disabled={listLoading || filters.offset === 0} onClick={() => setFilters(current => ({ ...current, offset: Math.max(0, current.offset - PAGE_SIZE) }))}>上一页</button>
          <button className="secondary" disabled={listLoading || filters.offset + PAGE_SIZE >= directory.total || filters.offset >= 100000} onClick={() => setFilters(current => ({ ...current, offset: current.offset + PAGE_SIZE }))}>下一页</button>
        </div></div>
      </>}
    </section>
    <footer className="users-methodology"><details><summary>口径说明</summary>
      <p>所有日期按北京时间 (UTC+8) 统计，DAU / WAU / MAU 按用户去重；真实个人订阅不含网摘与一次性链接集。</p>
      <p>7 类主动行为：阅读历史（reading_history）、阅读进度（reading_progress）、播放进度（playback_progress）、文章行为（article_events）、探索行为（explore_article_events）、添加个人订阅（feeds）、登录与续期（refresh_tokens）。不含被动曝光。</p>
      <p>留存仅统计目标日已结束的成熟注册队列：D1 为次日活跃，W1 为注册后第 1–7 天内回访，D7 为第 7 天活跃。小于 10 人的队列仅供参考。</p>
      <p>重复行为的阅读、播放及登录续期时间戳会原地更新，文章行为仅保留 90 天；历史活跃与留存是保守下界，不代表完整历史。概览可缓存 15 秒，手动刷新不自动轮询。</p>
    </details></footer>
  </div>
}
