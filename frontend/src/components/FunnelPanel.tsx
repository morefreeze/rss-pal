import { useState } from 'react'
import type { MonitoringResponse } from '../api/monitoring'

type Funnel = NonNullable<MonitoringResponse['funnel']>
const stages = [
  ['public_view', '公开/分享访问'], ['cta_click', '点击转化 CTA'],
  ['register_success', '完成注册'], ['first_subscribe', '确认首个订阅'],
  ['first_read', '首次打开文章'], ['d1_return', '首读后回访'],
] as const
const entryLabels: Record<string, string> = { landing: '公开首页', share: '文章分享', direct: '直接访问', other: '其他' }
const entryLabel = (entry: string) => entryLabels[entry] || entry
const number = (value: number) => value.toLocaleString('zh-CN')
const rate = (value: number, total: number) => total > 0 ? `${(value / total * 100).toFixed(1)}%` : '—'
const orderedSteps = (steps: Funnel['steps']) => stages.map(([step, label]) => ({
  step, label,
  visitors: steps.find(row => row.step === step)?.visitors ?? 0,
  events: steps.find(row => row.step === step)?.events ?? 0,
}))

export default function FunnelPanel({ funnel }: { funnel: MonitoringResponse['funnel'] }) {
  const [selectedEntry, setSelectedEntry] = useState<string | null>(null)
  const entry = funnel?.by_entry.find(row => row.entry === selectedEntry)
  const steps = orderedSteps(entry?.steps ?? funnel?.steps ?? [])
  const [view, , registered, , read, returned] = steps
  const maxVisitors = Math.max(0, ...steps.map(row => row.visitors))
  const activeLabel = entry ? entryLabel(entry.entry) : '全部入口'

  return <section className="card monitor-section monitor-funnel" aria-labelledby="monitor-funnel">
    <h3 id="monitor-funnel">转化漏斗</h3>
    {funnel ? <>
      <div className="funnel-entry-switcher" role="group" aria-label="筛选漏斗入口">
        <button type="button" aria-pressed={!entry} onClick={() => setSelectedEntry(null)}>全部入口</button>
        {funnel.by_entry.map(row => <button type="button" key={row.entry}
          aria-pressed={entry?.entry === row.entry} onClick={() => setSelectedEntry(row.entry)}>
          {entryLabel(row.entry)}
        </button>)}
      </div>
      <p className="text-muted text-sm">采集开始于 {new Date(funnel.collection_since).toLocaleString('zh-CN', { hour12: false })} · 按匿名浏览器标识去重</p>
      {funnel.partial && <p className="monitor-notice text-sm">仅覆盖采集开始后的漏斗数据，所选窗口不完整。</p>}
      <p className="funnel-selection text-muted text-sm" role="status">当前入口：{activeLabel}</p>
      <div role="group" aria-label="核心转化指标">
        <dl className="funnel-kpis">
          {[
            ['公开/分享访问', number(view.visitors), '独立访客'],
            ['访问 → 注册', rate(registered.visitors, view.visitors), '完成注册 / 访问'],
            ['注册 → 首读', rate(read.visitors, registered.visitors), '首次打开文章 / 注册'],
            ['首读 → 回访', rate(returned.visitors, read.visitors), '首读后回访 / 首读'],
          ].map(([label, value, hint]) => <div key={label} className="funnel-kpi">
            <dt>{label}</dt><dd>{value}</dd><small className="text-muted">{hint}</small>
          </div>)}
        </dl>
      </div>
      <h4>阶段转化 · {activeLabel}</h4>
      <p className="text-muted text-sm">条形长度按当前入口最大阶段 UV 缩放；较上步、较首步均按独立访客计算。</p>
      {steps.every(row => row.events === 0) && <p className="funnel-empty text-muted">
        {entry ? '当前入口在所选时间段内暂无事件。' : '所选时间段内暂无漏斗事件。'}
      </p>}
      <ol className="funnel-stages" aria-label="六阶段转化明细">
        {steps.map((row, i) => {
          const width = row.visitors > 0 && maxVisitors > 0 ? Math.min(100, Math.max(2, row.visitors / maxVisitors * 100)) : 0
          return <li key={row.step}>
            <div className="funnel-stage-volume">
              <span className="funnel-stage-label"><span className="funnel-stage-number" aria-hidden="true">{String(i + 1).padStart(2, '0')}</span>{row.label}</span>
              <div className="funnel-bar-track" aria-hidden="true"><span className="funnel-bar-fill" style={{ width: `${width}%` }} /></div>
            </div>
            <dl className="funnel-stage-metrics">
              <div><dt>独立访客</dt><dd>{number(row.visitors)}</dd></div>
              <div><dt>事件数</dt><dd>{number(row.events)}</dd></div>
              <div><dt>较上步</dt><dd>{i ? rate(row.visitors, steps[i - 1].visitors) : '—'}</dd></div>
              <div><dt>较首步</dt><dd>{rate(row.visitors, view.visitors)}</dd></div>
            </dl>
          </li>
        })}
      </ol>
      <h4 id="funnel-entry-comparison">入口来源对比 · 各阶段独立访客</h4>
      <p className="text-muted text-sm">对比各入口的阶段规模与转化率；窄屏可横向滚动查看全部列。</p>
      <div className="monitor-table-wrap funnel-comparison" role="region" aria-labelledby="funnel-entry-comparison" tabIndex={0}>
        <table aria-label="入口来源对比">
          <thead><tr>{['入口', ...stages.map(([, label]) => label), 'CTA 点击率', '访问→注册', '注册→首读'].map(label => <th scope="col" key={label}>{label}</th>)}</tr></thead>
          <tbody>{funnel.by_entry.map(row => {
            const values = orderedSteps(row.steps)
            const [views, clicks, registrations, , reads] = values
            return <tr key={row.entry} aria-current={entry?.entry === row.entry ? 'true' : undefined}>
              <th scope="row">{entryLabel(row.entry)}</th>
              {values.map(value => <td key={value.step}>{number(value.visitors)}</td>)}
              <td>{rate(clicks.visitors, views.visitors)}</td>
              <td>{rate(registrations.visitors, views.visitors)}</td>
              <td>{rate(reads.visitors, registrations.visitors)}</td>
            </tr>
          })}</tbody>
        </table>
      </div>
      <p className="text-muted text-sm">首次入口归因。比率为窗口内阶段人数之比，并非同一批用户的顺序转化，可能超过 100%。短链站与主站分别去重，仅通过分享注册链接延续入口分类。</p>
      <p className="text-muted text-sm">首篇阅读按首次打开文章页记录；次日回访按首读至少 20 小时后访问、每 UTC 日一次。浏览器禁用追踪或清除存储会影响统计。</p>
    </> : <p className="text-muted">漏斗统计暂不可用</p>}
  </section>
}
