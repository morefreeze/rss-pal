export default function InvalidShareState() {
  return <section className="public-reader-state card">
    <h2>分享链接无效或已过期</h2>
    <p className="text-muted">这条链接可能已过期，或已被分享者撤销。</p>
    <div className="public-reader-ctas">
      <a className="public-reader-primary-cta" href="https://rss.morefreeze.top/">了解 RSS Pal</a>
      <a href="https://rss.morefreeze.top/register">免费开始使用</a>
    </div>
  </section>
}
