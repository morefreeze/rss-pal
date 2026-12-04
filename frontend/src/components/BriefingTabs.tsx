import { Link } from 'react-router-dom'
import { setBriefingLastTab, BriefingTab } from '../api/client'
import './BriefingPage.css'

interface Props {
  current: BriefingTab
}

export default function BriefingTabs({ current }: Props) {
  const onClick = (tab: BriefingTab) => {
    setBriefingLastTab(tab).catch(() => { /* best-effort */ })
  }

  return (
    <div role="tablist" aria-label="简报周期" className="briefing-tabs">
      <Link
        to="/daily"
        role="tab"
        aria-selected={current === 'daily'}
        onClick={() => onClick('daily')}
        className={`briefing-tab${current === 'daily' ? ' active' : ''}`}
      >
        日报
      </Link>
      <Link
        to="/weekly"
        role="tab"
        aria-selected={current === 'weekly'}
        onClick={() => onClick('weekly')}
        className={`briefing-tab${current === 'weekly' ? ' active' : ''}`}
      >
        周报
      </Link>
    </div>
  )
}
