import UiIcon from './UiIcon'
import { useEffect, useState } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router-dom'
import { useBreakpoint } from '../hooks/useBreakpoint'
import './AdminLayout.css'

export default function AdminLayout({ user }: { user: { is_admin: boolean } | null }) {
  const [open, setOpen] = useState(false)
  const desktop = useBreakpoint() === 'desktop'
  const { pathname } = useLocation()
  useEffect(() => { setOpen(false) }, [pathname])
  if (!user?.is_admin) return <div className="card">仅管理员可访问后台管理</div>
  return <div className="admin-workspace">
    <aside className="admin-sidebar" aria-label="后台管理">
      <h2>后台管理</h2>
      {!desktop && <button className="secondary admin-menu-toggle" aria-expanded={open} aria-controls="admin-sidebar-nav" onClick={() => setOpen(value => !value)}><UiIcon name="panelLeft" /> 后台菜单</button>}
      {(desktop || open) && <nav id="admin-sidebar-nav" aria-label="后台导航">
        <NavLink to="/admin/users"><UiIcon name="user" /> 用户数据</NavLink>
        <NavLink to="/admin/feed-catalog"><UiIcon name="book" /> 公共推荐目录</NavLink>
        <NavLink to="/admin/newsletter"><UiIcon name="articles" /> 周刊工作台</NavLink>
        <NavLink to="/admin/feedback"><UiIcon name="feedback" /> 用户反馈</NavLink>
        <NavLink to="/admin/monitoring"><UiIcon name="shield" /> 运行监控</NavLink>
        <NavLink to="/admin/ai"><UiIcon name="bot" /> AI 模型配置</NavLink>
        <NavLink to="/admin/status"><UiIcon name="activity" /> 服务状态</NavLink>
        <NavLink to="/admin/integrations/englife"><UiIcon name="link" /> englife 连接</NavLink>
      </nav>}
    </aside>
    <section className="admin-content" aria-label="后台内容"><Outlet /></section>
  </div>
}
