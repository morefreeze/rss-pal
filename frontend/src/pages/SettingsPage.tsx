import UiIcon from '../components/UiIcon'
import LocalAISettings from '../components/LocalAISettings'
import type { User } from '../App'
import NicknameSetup from '../components/NicknameSetup'
import { useState, useEffect, useCallback, useRef } from 'react'
import { Link } from 'react-router-dom'
import { getTemplates, createTemplate, deleteTemplate, setDefaultTemplate, createInviteCode, getInviteCodes, changePassword, polishPrompt, getBookmarkletToken, regenerateBookmarkletToken, listBackups, createBackupNow, restoreBackup, restoreBackupUpload, downloadBackup, BackupFile, SummaryTemplate, InviteCode } from '../api/client'
import { toast } from '../utils/toast'
import { useReaderSettings } from '../hooks/useReaderSettings'
import { useTheme, type Theme } from '../util/theme'
import IPhoneShortcutInstall from '../components/IPhoneShortcutInstall'
import ShortcutConnection from '../components/ShortcutConnection'
import AccountLoginMethods from '../components/AccountLoginMethods'
import MobilePushSettings from '../components/MobilePushSettings'
import FeedbackModal from '../components/FeedbackModal'
import FeedbackAttachmentImage from '../components/FeedbackAttachmentImage'
import { listMyFeedback, feedbackCategoryLabels, feedbackStatusLabels, type UserFeedbackDTO } from '../api/feedback'

const STYLE_OPTIONS = [
  { value: 'bullets', label: '要点列表' },
  { value: 'analysis', label: '深度分析' },
  { value: 'oneliner', label: '一句话摘要' },
  { value: 'casual', label: '轻松口语' },
  { value: 'academic', label: '学术风格' },
]

interface SettingsPageProps {
  user?: User | null
  onUserUpdate?: (user: User) => void
}

function PromptField({
  label, value, onChange, rows = 3
}: {
  label: string
  value: string
  onChange: (v: string) => void
  rows?: number
}) {
  const [polishing, setPolishing] = useState(false)
  const [polished, setPolished] = useState<string | null>(null)

  const handlePolish = async () => {
    if (!value.trim()) {
      toast.error('请先填写 Prompt 内容')
      return
    }
    setPolishing(true)
    setPolished(null)
    try {
      const result = await polishPrompt(value)
      setPolished(result)
    } catch {
      toast.error('AI 润色失败，请重试')
    } finally {
      setPolishing(false)
    }
  }

  return (
    <div className="mb-1">
      <div className="flex-between" style={{ marginBottom: 4 }}>
        <label className="text-sm text-bold">{label}</label>
        <button
          type="button"
          className="secondary"
          style={{ fontSize: 11, padding: '2px 8px' }}
          onClick={handlePolish}
          disabled={polishing}
        >
          {polishing ? '润色中...' : '✨ AI 润色'}
        </button>
      </div>
      <textarea
        value={value}
        onChange={e => onChange(e.target.value)}
        rows={rows}
        style={{ width: '100%' }}
      />
      {polished !== null && (
        <div style={{ marginTop: 6, padding: 10, background: '#f0fdf4', borderRadius: 6, border: '1px solid #bbf7d0' }}>
          <div className="text-sm text-bold" style={{ marginBottom: 4, color: '#16a34a' }}>润色结果：</div>
          <div className="text-sm" style={{ whiteSpace: 'pre-wrap', marginBottom: 8 }}>{polished}</div>
          <div className="flex gap-2">
            <button type="button" style={{ fontSize: 12, padding: '3px 10px' }} onClick={() => { onChange(polished); setPolished(null) }}>
              使用润色版
            </button>
            <button type="button" className="secondary" style={{ fontSize: 12, padding: '3px 10px' }} onClick={() => setPolished(null)}>
              取消
            </button>
          </div>
        </div>
      )}
    </div>
  )
}

function buildBookmarkletJS(apiBase: string, token: string): string {
  // We open a same-origin receiver page on the RSS Pal host and let it POST
  // to /api/bookmarklet/capture from its own origin (no foreign-CSP / mixed-
  // content issues). The payload is base64-encoded into the receiver's URL
  // fragment — fragments are client-only (never sent over the wire) and
  // survive Cross-Origin-Opener-Policy: same-origin (set by sites like
  // rockpapershotgun.com), which severs window.opener and broke an earlier
  // postMessage-handshake design.
  //
  // Pre-trim on a clone of documentElement: drops executable scripts/style/link/noscript
  // (≈60× shrink on mp.weixin.qq.com — 3 MiB → 50 KiB — also keeping the
  // resulting URL fragment well under browser limits) and promotes data-src
  // into src so lazy-loaded article images survive the round trip. The live
  // DOM is not mutated. Carry runtime-only MathJax TeX into clone annotations;
  // keep inert JSON-LD and math/tex sources for server-side extraction.
  const code = `(function(){
var c=document.documentElement.cloneNode(true);
try{
  var mj=window.MathJax;
  var mathItems=mj&&mj.startup&&mj.startup.document&&mj.startup.document.math;
  if(mathItems){
    var mathRoots=document.querySelectorAll('mjx-container');
    var mathClones=c.querySelectorAll('mjx-container');
    Array.from(mathItems).forEach(function(item){
      try{
        var tex=item&&item.math;
        if(typeof tex!=='string'||!tex.trim())return;
        var input=item.inputJax;
        if(input&&input.name&&input.name!=='TeX')return;
        var index=Array.prototype.indexOf.call(mathRoots,item.typesetRoot);
        if(index<0)return;
        var target=mathClones[index];
        if(!target.querySelector('annotation[encoding="application/x-tex"]')){
          var annotation=document.createElement('annotation');
          annotation.setAttribute('encoding','application/x-tex');
          annotation.textContent=tex;
          target.appendChild(annotation);
        }
        var display=item.display;
        if(typeof display==='boolean')target.setAttribute('display',String(display));
      }catch(e){}
    });
  }
}catch(e){}
c.querySelectorAll('script:not([type="application/ld+json" i]):not([type^="math/tex" i]),style,link,noscript,template,pre button.copy-code').forEach(function(n){n.remove();});
if(location.hostname==='mp.weixin.qq.com'){
  var sources=document.querySelectorAll('#publish_time');
  var published='';
  for(var i=0;i<sources.length&&!published;i++){
    if(sources[i].closest('aside,nav,footer,[class*="comment"],[id*="comment"],[itemprop="comment"],[itemtype$="/Comment"],[class*="related"],[id*="related"],[class*="recommend"],[id*="recommend"]'))continue;
    var values=[sources[i].getAttribute('datetime'),sources[i].getAttribute('content'),sources[i].textContent];
    for(var j=0;j<values.length;j++){
      var value=(values[j]||'').trim();
      if(/^\\d{4}(?:-\\d{1,2}-\\d{1,2}|年\\d{1,2}月\\d{1,2}日)(?:$|[T\\s])/.test(value)){published=value;break;}
    }
  }
  if(published){
    var meta=document.createElement('meta');
    meta.setAttribute('name','rsspal:wechat_publish_time');
    meta.setAttribute('content',published);
    c.querySelector('head').appendChild(meta);
  }
}
c.querySelectorAll('img').forEach(function(i){
  var s=(i.getAttribute('src')||'').trim();
  if(!s||s.indexOf('data:')===0){
    var lazy=i.getAttribute('data-src')||i.getAttribute('data-original')||i.getAttribute('data-actual-src')||i.getAttribute('data-lazy-src')||i.getAttribute('data-original-src');
    if(lazy)i.setAttribute('src',lazy.trim());
  }
  if(!i.getAttribute('srcset')){
    var ss=i.getAttribute('data-srcset')||i.getAttribute('data-lazy-srcset');
    if(ss)i.setAttribute('srcset',ss.trim());
  }
});
var payload=JSON.stringify({token:'${token}',url:location.href,title:document.title,html:c.outerHTML});
var b64;
try{b64=btoa(unescape(encodeURIComponent(payload)));}catch(e){alert('RSS Pal: 编码失败 '+e.message);return;}
var w=window.open('${apiBase}/bookmarklet-receiver.html#'+b64,'_blank');
if(!w){alert('RSS Pal: 请允许此页面弹窗后再试');return;}
})();`
  return 'javascript:' + encodeURIComponent(code)
}

function BackupSection({ isAdmin }: { isAdmin: boolean }) {
  const [files, setFiles] = useState<BackupFile[]>([])
  const [dir, setDir] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const load = async () => {
    setLoading(true)
    setError('')
    try {
      const data = await listBackups()
      setFiles(data.backups || [])
      setDir(data.dir || '')
    } catch (err: any) {
      if (err?.response?.status === 403) setError('需要管理员权限')
      else setError('加载失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (isAdmin) load()
    else setLoading(false)
  }, [isAdmin])

  const handleBackupNow = async () => {
    setBusy(true)
    try {
      await createBackupNow()
      toast.success('备份完成')
      await load()
    } catch {
      toast.error('备份失败')
    } finally {
      setBusy(false)
    }
  }

  const handleRestore = async (name: string) => {
    const ok = window.confirm(
      `确定从 ${name} 恢复吗？\n\n` +
      `- 现有订阅按 URL 合并（已存在则保留当前状态，仅补缺）\n` +
      `- 标签 / 兴趣分类 / 兴趣主题会按自然键 upsert\n` +
      `- 文章相关的 tag/preference 不会恢复（文章会重新抓）`
    )
    if (!ok) return
    setBusy(true)
    try {
      const result = await restoreBackup(name)
      const s = result.stats
      toast.success(`已恢复：${s.feeds} feeds / ${s.user_tags} tags / ${s.interest_categories} cats / ${s.interest_topics} topics`)
      if (s.skipped_article_link > 0) {
        toast.info(`${s.skipped_article_link} 条 article-linked 记录已跳过（无法重新关联）`)
      }
    } catch {
      toast.error('恢复失败')
    } finally {
      setBusy(false)
    }
  }

  // Download: paired backups come back as one .tar.gz, lone metadata as a
  // raw .json — either way the user gets exactly one file per click.
  const handleDownload = async (f: BackupFile) => {
    setBusy(true)
    try {
      await downloadBackup(f.name, f.has_saved)
      toast.success(f.has_saved ? '已下载 .tar.gz（含网摘）' : '已下载 .json（无网摘归档）')
    } catch (err: any) {
      const msg = err?.response?.data?.error || err?.message || '未知错误'
      toast.error(`下载失败：${msg}`)
    } finally {
      setBusy(false)
    }
  }

  // Upload-restore: user picks either
  //   - a single .tar.gz / .tgz bundle (what 下载 produces for paired
  //     backups), or
  //   - one .json (metadata) and optionally its .saved.json.gz sibling.
  // Files are classified by extension so picker order doesn't matter.
  const uploadInputRef = useRef<HTMLInputElement>(null)

  const handleUploadRestore = async (files: FileList | null) => {
    if (!files || files.length === 0) return
    let archive: File | null = null
    let metadata: File | null = null
    let saved: File | null = null
    const rejected: string[] = []
    for (const f of Array.from(files)) {
      const lower = f.name.toLowerCase()
      if (lower.endsWith('.tar.gz') || lower.endsWith('.tgz')) {
        if (archive) rejected.push(f.name)
        else archive = f
      } else if (lower.endsWith('.saved.json.gz') || lower.endsWith('.json.gz')) {
        if (saved) rejected.push(f.name)
        else saved = f
      } else if (lower.endsWith('.json')) {
        if (metadata) rejected.push(f.name)
        else metadata = f
      } else {
        rejected.push(f.name)
      }
    }
    if (rejected.length > 0) {
      toast.error(`忽略未识别或重复的文件：${rejected.join(', ')}`)
      return
    }
    if (archive && (metadata || saved)) {
      toast.error('请选择 .tar.gz 单文件，或选择 .json (+ 可选 .saved.json.gz)，二者不可混用')
      return
    }
    if (!archive && !metadata) {
      toast.error('请选择 .tar.gz、或 .json 备份元数据文件')
      return
    }
    const size = (archive?.size ?? 0) + (metadata?.size ?? 0) + (saved?.size ?? 0)
    const ok = window.confirm(
      `确定恢复以下文件吗？\n\n` +
      (archive
        ? `归档：${archive.name}\n`
        : `元数据：${metadata!.name}\n` +
          (saved ? `网摘归档：${saved.name}\n` : `（未选择 .saved.json.gz；将只恢复订阅/标签/兴趣，跳过网摘）\n`)) +
      `共 ${(size / 1024).toFixed(1)} KB\n\n` +
      `合并规则同左侧已有备份恢复。`
    )
    if (!ok) {
      if (uploadInputRef.current) uploadInputRef.current.value = ''
      return
    }
    setBusy(true)
    try {
      const result = archive
        ? await restoreBackupUpload({ archive })
        : await restoreBackupUpload({ metadata: metadata!, saved })
      const s = result.stats
      toast.success(`已恢复：${s.feeds} feeds / ${s.user_tags} tags / ${s.interest_categories} cats / ${s.interest_topics} topics`)
      if (s.skipped_article_link > 0) {
        toast.info(`${s.skipped_article_link} 条 article-linked 记录已跳过（无法重新关联）`)
      }
    } catch (err: any) {
      const msg = err?.response?.data?.error || err?.message || '未知错误'
      toast.error(`上传恢复失败：${msg}`)
    } finally {
      setBusy(false)
      if (uploadInputRef.current) uploadInputRef.current.value = ''
    }
  }

  if (!isAdmin) return null

  return (
    <div className="card mb-2">
      <div className="flex-between mb-1">
        <h3>备份与恢复</h3>
        <div style={{ display: 'flex', gap: 8 }}>
          <button
            className="secondary"
            onClick={() => uploadInputRef.current?.click()}
            disabled={busy}
            style={{ fontSize: 13 }}
            title="从本地选择备份文件恢复（不写入服务器 backups 目录）"
          >
            上传恢复
          </button>
          <button onClick={handleBackupNow} disabled={busy} style={{ fontSize: 13 }}>
            {busy ? '...' : '立即备份'}
          </button>
        </div>
      </div>
      <input
        ref={uploadInputRef}
        type="file"
        accept=".json,.gz,.tgz,.tar.gz"
        multiple
        style={{ display: 'none' }}
        onChange={e => handleUploadRestore(e.target.files)}
      />
      <p className="text-muted text-sm mb-2">
        快照内容：订阅源、标签、兴趣分类与主题、用户偏好。文章本体不在备份内（worker 会重新抓）。
        文件存在主机 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>./backups/</code>
        （容器内 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>{dir || '/backups'}</code>），
        每次 feed 增删后 5 分钟自动备份，每日定时一次；保留策略 7 天 / 周 / 月分级。
        「下载」单文件:无网摘 = <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>.json</code>,有网摘 = <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>.tar.gz</code>。「上传恢复」接收单个 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>.tar.gz</code>,或裸的 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>.json</code>(+ 可选 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>.saved.json.gz</code>)。
      </p>
      {loading ? (
        <div className="text-muted text-sm">加载中...</div>
      ) : error ? (
        <div className="text-sm" style={{ color: '#dc2626' }}>{error}</div>
      ) : files.length === 0 ? (
        <div className="text-muted text-sm">还没有备份文件，点击"立即备份"创建第一份</div>
      ) : (
        <div>
          {files.map(f => (
            <div key={f.name} className="flex-between" style={{ padding: '6px 0', borderBottom: '1px solid var(--border)' }}>
              <div>
                <code style={{ background: 'var(--code-bg)', padding: '2px 8px', borderRadius: 4, fontSize: 12 }}>
                  {f.name}
                </code>
                <span className="text-muted text-sm" style={{ marginLeft: 8 }}>
                  {new Date(f.created_at).toLocaleString('zh-CN')} · {(f.size / 1024).toFixed(1)} KB
                </span>
              </div>
              <div style={{ display: 'flex', gap: 6 }}>
                <button
                  className="secondary"
                  style={{ fontSize: 12, padding: '2px 10px' }}
                  onClick={() => handleDownload(f)}
                  disabled={busy}
                  title={f.has_saved ? '下载 .tar.gz（含网摘归档）' : '下载 .json'}
                >
                  下载
                </button>
                <button
                  className="secondary"
                  style={{ fontSize: 12, padding: '2px 10px' }}
                  onClick={() => handleRestore(f.name)}
                  disabled={busy}
                >
                  恢复
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

function BookmarkletSection() {
  const [token, setToken] = useState<string | null>(null)
  const [revealed, setRevealed] = useState(false)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    getBookmarkletToken().then(setToken).catch(() => setToken(null))
  }, [])

  const handleRegenerate = async () => {
    if (token && !confirm('重新生成会让旧书签失效，确认?')) return
    setBusy(true)
    try {
      const t = await regenerateBookmarkletToken()
      setToken(t)
      setRevealed(true)
      toast.success('Token 已生成，请重新拖动书签')
    } catch {
      toast.error('生成失败，请重试')
    } finally {
      setBusy(false)
    }
  }

  const apiBase = window.location.origin
  const bookmarkletJS = token ? buildBookmarkletJS(apiBase, token) : ''
  const masked = token ? token.slice(0, 6) + '…' + token.slice(-4) : '尚未生成'

  return (
    <div className="card mb-2">
      <h3 className="mb-1">📌 浏览器抓取</h3>
      <div className="mb-2" style={{ padding: 12, border: '1px solid var(--border)', borderRadius: 8 }}>
        <h4 className="mb-1">iPhone 共享到 RSS Pal</h4>
        <p className="text-sm mb-2">安装并连接账号后，长按链接 → 共享 → 加入 RSS Pal，即可保存到网摘。浏览器和添加到主屏幕的 App 都能使用。</p>
        <IPhoneShortcutInstall />
        <ShortcutConnection />
        <p className="text-muted text-sm" style={{ marginTop: 8 }}>共享链接会保存为独立网摘。圈选后加入当前文章“待抓取”仍通过阅读页底部操作条完成。</p>
      </div>
      <p className="text-muted text-sm mb-2">
        把下方按钮拖到浏览器书签栏。在任何网页点一下，就把当前页发回 RSS Pal —
        匹配到已有文章则更新内容，否则保存到「⭐ 网摘」feed。结果会在新标签页提示，成功后自动关闭。
      </p>

      {token ? (
        <div style={{ marginBottom: 12 }}>
          <a
            href={bookmarkletJS}
            draggable
            onClick={e => e.preventDefault()}
            style={{
              display: 'inline-block',
              padding: '8px 16px',
              background: '#222',
              color: '#fff',
              borderRadius: 6,
              textDecoration: 'none',
              fontSize: 14,
              cursor: 'grab',
            }}
          >
            ⭐ 发送到 RSS Pal
          </a>
          <span className="text-muted text-sm" style={{ marginLeft: 12 }}>
            <UiIcon name="back" /> 拖到书签栏
          </span>
        </div>
      ) : (
        <div className="text-muted text-sm mb-2">点「生成 Token」获取你的第一个 token。</div>
      )}

      <div className="flex gap-2" style={{ alignItems: 'center', flexWrap: 'wrap' }}>
        <span className="text-sm">Token:</span>
        <code style={{ background: 'var(--code-bg)', padding: '3px 8px', borderRadius: 4, fontSize: 12 }}>
          {revealed && token ? token : masked}
        </code>
        {token && (
          <button
            type="button"
            className="secondary"
            style={{ fontSize: 12, padding: '3px 10px' }}
            onClick={() => setRevealed(v => !v)}
          >
            {revealed ? '隐藏' : '显示'}
          </button>
        )}
        <button
          type="button"
          style={{ fontSize: 12, padding: '3px 10px' }}
          onClick={handleRegenerate}
          disabled={busy}
        >
          {busy ? '...' : token ? <><UiIcon name="refresh" /> 重新生成</> : '生成 Token'}
        </button>
      </div>
      {token && (
        <p className="text-muted text-sm" style={{ marginTop: 8, marginBottom: 0 }}>
          ⚠️ 重新生成后旧书签会失效，需要重新拖一次。
        </p>
      )}
    </div>
  )
}

function ExtensionSection() {
  const [token, setToken] = useState<string | null>(null)
  const [step, setStep] = useState<'intro' | 'install' | 'configure'>('intro')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    getBookmarkletToken().then(setToken).catch(() => setToken(null))
  }, [])

  const apiBase = window.location.origin

  // Expose config for the extension popup to auto-detect
  useEffect(() => {
    if (token) {
      (window as any).__RSS_PAL_CONFIG = { serverUrl: apiBase, token }
    }
    return () => { delete (window as any).__RSS_PAL_CONFIG }
  }, [token, apiBase])

  const handleCopyToken = () => {
    if (!token) return
    navigator.clipboard.writeText(token).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    })
  }

  const handleCopyServerUrl = () => {
    navigator.clipboard.writeText(apiBase).then(() => {
      toast.success('已复制服务器地址')
    })
  }

  const handleOpenChromeExtensions = () => {
    const url = 'chrome://extensions/'
    // window.open MUST be called synchronously in the click handler or popup
    // blockers reject it. Chrome silently refuses chrome:// navigation from
    // web pages, so open about:blank — the new-tab address bar is auto-focused
    // and the user can ⌘V + Enter.
    window.open('about:blank', '_blank', 'noopener,noreferrer')
    navigator.clipboard.writeText(url).then(
      () => toast.success('已复制 chrome://extensions/，在新标签按 ⌘V 回车'),
      () => toast.error('复制失败，请手动复制 chrome://extensions/'),
    )
  }

  const handleInstallExtension = () => {
    const link = document.createElement('a')
    link.href = `${apiBase}/rss-pal-extension.zip`
    link.download = 'rss-pal-extension.zip'
    document.body.appendChild(link)
    link.click()
    link.remove()
    setStep('install')
  }

  return (
    <div className="card mb-2">
      <h3 className="mb-1">🧩 Chrome 扩展</h3>
      <p className="text-muted text-sm mb-2">
        安装浏览器扩展后，在任何网页点击扩展图标即可一键保存 — 支持微信公众号等需要 JS 渲染的页面，比书签方式更稳定。
      </p>

      {step === 'intro' && (
        <div>
          <div className="flex gap-2 mb-2" style={{ flexWrap: 'wrap' }}>
            <button type="button" onClick={handleInstallExtension}>
              <UiIcon name="package" /> 安装扩展
            </button>
            <button type="button" className="secondary" onClick={() => setStep('configure')}>
              <UiIcon name="settings" /> 已安装，去配置
            </button>
          </div>
          <div style={{ marginTop: 8, padding: '10px 12px', background: 'var(--hover-bg, #f6f8fa)', borderRadius: 6 }}>
            <p className="text-sm" style={{ margin: 0 }}>
              <strong>扩展 vs 书签的区别：</strong>
            </p>
            <ul className="text-sm text-muted" style={{ margin: '4px 0 0', paddingLeft: 18 }}>
              <li>扩展获取 <strong>JS 渲染后</strong> 的完整页面内容（书签只能拿到初始 HTML）</li>
              <li>微信文章图片、SPA 页面支持更好</li>
              <li>点击工具栏图标即可，不需要拖拽书签</li>
            </ul>
          </div>
        </div>
      )}

      {step === 'install' && (
        <div>
          <div style={{ padding: '12px', background: 'var(--hover-bg, #f6f8fa)', borderRadius: 6, marginBottom: 12 }}>
            <p className="text-sm" style={{ margin: '0 0 8px' }}><strong>安装步骤：</strong></p>
            <ol className="text-sm" style={{ margin: 0, paddingLeft: 20, lineHeight: 1.8 }}>
              <li>
                解压下载的扩展 zip（如果未发起下载，
                <a href={`${apiBase}/rss-pal-extension.zip`} download style={{ color: 'var(--accent)' }}>
                  点击这里下载
                </a>）
              </li>
              <li>
                打开 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3 }}>chrome://extensions/</code>
                <button
                  type="button"
                  className="secondary"
                  style={{ marginLeft: 8, fontSize: 11, padding: '2px 8px' }}
                  onClick={handleOpenChromeExtensions}
                  title="复制 URL 并打开新标签，在新标签粘贴回车即可"
                >
                  复制并打开新标签
                </button>
              </li>
              <li>打开右上角「开发者模式」</li>
              <li>点击「加载已解压的扩展程序」，选择解压后的 <code style={{ background: 'var(--code-bg)', padding: '1px 6px', borderRadius: 3, fontSize: 12 }}>extension/</code> 目录</li>
              <li>安装完成后，点击下方「已安装 → 下一步配置」</li>
            </ol>
          </div>
          <div className="flex gap-2">
            <button type="button" className="secondary" onClick={() => setStep('configure')}>
              已安装 → 下一步配置
            </button>
            <button type="button" className="secondary" onClick={() => setStep('intro')}>
              <UiIcon name="back" /> 返回
            </button>
          </div>
        </div>
      )}

      {step === 'configure' && (
        <div>
          {token && (
            <div style={{ padding: '12px', background: 'var(--accent-soft, #eff6ff)', border: '1px solid var(--accent, #3b82f6)', borderRadius: 6, marginBottom: 12 }}>
              <p className="text-sm" style={{ margin: '0 0 8px' }}>
                <strong>✨ 推荐：一键配置（无需复制粘贴）</strong>
              </p>
              <button
                type="button"
                className="primary"
                onClick={() => {
                  const url = `${apiBase}/extension-config#serverUrl=${encodeURIComponent(apiBase)}&token=${encodeURIComponent(token)}`
                  window.open(url, '_blank', 'noopener,noreferrer')
                }}
              >
                一键配置扩展
              </button>
              <p className="text-muted text-sm" style={{ margin: '8px 0 0' }}>
                打开新标签后，扩展会自动填入配置（需先安装扩展）
              </p>
            </div>
          )}
          <p className="text-sm mb-2">或手动在扩展设置页填入以下信息：</p>
          <div style={{ marginBottom: 12 }}>
            <div className="flex gap-2" style={{ alignItems: 'center', marginBottom: 8 }}>
              <span className="text-sm text-bold" style={{ minWidth: 80 }}>服务器：</span>
              <code style={{ background: 'var(--code-bg)', padding: '3px 8px', borderRadius: 4, fontSize: 12 }}>
                {apiBase}
              </code>
              <button
                type="button"
                className="secondary"
                style={{ fontSize: 11, padding: '2px 8px' }}
                onClick={handleCopyServerUrl}
              >
                复制
              </button>
            </div>
            <div className="flex gap-2" style={{ alignItems: 'center' }}>
              <span className="text-sm text-bold" style={{ minWidth: 80 }}>Token：</span>
              {token ? (
                <>
                  <code style={{ background: 'var(--code-bg)', padding: '3px 8px', borderRadius: 4, fontSize: 12, wordBreak: 'break-all' }}>
                    {token.slice(0, 12)}…{token.slice(-8)}
                  </code>
                  <button
                    type="button"
                    className="secondary"
                    style={{ fontSize: 11, padding: '2px 8px' }}
                    onClick={handleCopyToken}
                  >
                    {copied ? '✓ 已复制' : '复制'}
                  </button>
                </>
              ) : (
                <span className="text-muted text-sm">请先生成 Token（上方书签区域）</span>
              )}
            </div>
          </div>
          <div className="flex gap-2">
            <button type="button" className="secondary" onClick={() => setStep('intro')}>
              <UiIcon name="back" /> 返回
            </button>
          </div>
        </div>
      )}
    </div>
  )
}

function MyFeedbackSection() {
  const [items, setItems] = useState<UserFeedbackDTO[]>([])
  const [total, setTotal] = useState(0)
  const [offset, setOffset] = useState(0)
  const [revision, setRevision] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [open, setOpen] = useState(false)
  useEffect(() => {
    let active = true
    setLoading(true); setError('')
    listMyFeedback({ limit: 20, offset }).then(result => {
      if (!active) return
      setItems(current => offset === 0 ? result.items : [...current, ...result.items.filter(item => !current.some(existing => existing.id === item.id))])
      setTotal(result.total)
    }).catch(() => { if (active) setError('加载反馈失败，请稍后重试') })
      .finally(() => { if (active) setLoading(false) })
    return () => { active = false }
  }, [offset, revision])
  return <section className="feedback-history" aria-label="我的反馈">
    <div className="feedback-history-header"><h3>我的反馈</h3><button className="btn-primary" onClick={() => setOpen(true)}>提交反馈</button></div>
    <p className="text-muted">在这里查看处理进度与管理员回复。</p>
    {error && <div className="feedback-error" role="alert">{error} <button className="btn-ghost" onClick={() => setRevision(value => value + 1)}>重试</button></div>}
    {!loading && !error && items.length === 0 && <p className="card">还没有提交过反馈，欢迎告诉我们你的建议。</p>}
    {items.map(item => <article className="card" key={item.id}>
      <h3>#{item.id} {item.title || '未填写标题'}</h3>
      <div className="feedback-meta"><span className={`feedback-badge feedback-status-${item.status}`}>{feedbackStatusLabels[item.status]}</span><span className="feedback-badge">{feedbackCategoryLabels[item.category]}</span><time className="text-muted text-sm" dateTime={item.created_at}>{new Date(item.created_at).toLocaleString('zh-CN')}</time></div>
      <p className="feedback-content">{item.content}</p>
      <div className="feedback-images">{item.attachments.map(attachment => <FeedbackAttachmentImage key={attachment.id} feedbackId={item.id} attachment={attachment} />)}</div>
      {item.admin_reply && <aside className="feedback-reply"><h4>管理员回复</h4><p className="feedback-content">{item.admin_reply}</p>{item.replied_at && <time className="text-muted text-sm" dateTime={item.replied_at}>{new Date(item.replied_at).toLocaleString('zh-CN')}</time>}</aside>}
    </article>)}
    {loading && <p role="status">正在加载反馈…</p>}
    {!error && items.length < total && <button className="btn-ghost feedback-load-more" disabled={loading} onClick={() => setOffset(items.length)}>加载更多</button>}
    <FeedbackModal open={open} anonymous={false} onClose={() => setOpen(false)} onSubmitted={() => { setOffset(0); setRevision(value => value + 1) }} />
  </section>
}

type TabId = 'appearance' | 'account' | 'ai' | 'tools' | 'feedback'

const TABS: { id: TabId; label: string }[] = [
  { id: 'appearance', label: '外观' },
  { id: 'account',    label: '账号' },
  { id: 'ai',         label: 'AI' },
  { id: 'tools',      label: '工具' },
  { id: 'feedback',   label: '意见反馈' },
]

function readTabFromHash(): TabId {
  const h = window.location.hash.replace(/^#/, '')
  if (h === 'appearance' || h === 'account' || h === 'ai' || h === 'tools' || h === 'feedback') return h
  return 'appearance'
}

function useSettingsTab(): [TabId, (t: TabId) => void] {
  const [tab, setTabState] = useState<TabId>(() => readTabFromHash())
  useEffect(() => {
    // Clean up a stale invalid hash on first mount so /settings#foo silently
    // becomes /settings#appearance instead of leaving #foo in the address bar.
    const raw = window.location.hash.slice(1)
    if (raw && raw !== tab) {
      history.replaceState(null, '', `${window.location.pathname}#${tab}`)
    }
    const onHash = () => setTabState(readTabFromHash())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  // Single source of truth: write the hash and let `hashchange` drive state.
  const setTab = useCallback((t: TabId) => {
    window.location.hash = t
  }, [])
  return [tab, setTab]
}

function SettingsTabs({ tab, onTab }: { tab: TabId; onTab: (t: TabId) => void }) {
  return (
    <div className="settings-tabs" role="tablist">
      {TABS.map(t => (
        <button
          key={t.id}
          role="tab"
          aria-selected={tab === t.id}
          className={tab === t.id ? 'settings-tab active' : 'settings-tab'}
          onClick={() => onTab(t.id)}
        >
          {t.label}
        </button>
      ))}
    </div>
  )
}

const THEME_META: { id: Theme; label: string; bg: string; fg: string; accent: string; border: string }[] = [
  { id: 'paper', label: 'Paper · 暖纸',  bg: '#f5edd6', fg: '#3a2f1a', accent: '#5b3b00', border: '#d9cdaa' },
  { id: 'quiet', label: 'Quiet · 静白',  bg: '#fafaf7', fg: '#1f2933', accent: '#3a5a40', border: '#e3e3de' },
  { id: 'pearl', label: 'Pearl · 珍珠',  bg: '#ebebeb', fg: '#262626', accent: '#0066cc', border: '#d4d4d4' },
  { id: 'night', label: 'Night · 夜读',  bg: '#1a1a1a', fg: '#d4d4d4', accent: '#7eb6ff', border: '#333333' },
  { id: 'neon',  label: 'Neon · 霓虹',   bg: '#0a1929', fg: '#d6e7ff', accent: '#00d9ff', border: '#1f3a5c' },
]

function ThemePicker() {
  const [theme, setTheme] = useTheme()
  return (
    <div>
      <div className="theme-grid">
        {THEME_META.map(t => (
          <button
            key={t.id}
            type="button"
            className={theme === t.id ? 'theme-swatch active' : 'theme-swatch'}
            onClick={() => setTheme(t.id)}
            aria-pressed={theme === t.id}
          >
            <span
              className="theme-swatch-preview"
              style={{ background: t.bg, color: t.fg, borderColor: t.border }}
            >
              <span className="swatch-title">Aa</span>
              <span className="swatch-dot" style={{ background: t.accent }} />
            </span>
            <span>{t.label}</span>
          </button>
        ))}
      </div>
      <div className="theme-preview">
        <h3 style={{ marginBottom: 6 }}>预览</h3>
        <p className="mb-1">这是一段示例正文，用来预览当前主题下的对比度和阅读感。</p>
        <div className="flex gap-2 mt-2" style={{ alignItems: 'center' }}>
          <button type="button">主按钮</button>
          <button type="button" className="btn-ghost">次按钮</button>
          <button type="button" className="btn-text">文本按钮</button>
          <code style={{ background: 'var(--code-bg)', padding: '2px 6px', borderRadius: 3, fontSize: 13 }}>
            const x = 1
          </code>
        </div>
      </div>
    </div>
  )
}

function AppearanceTab({ readerSettings }: { readerSettings: ReturnType<typeof useReaderSettings> }) {
  return (
    <>
      <div className="card mb-2">
        <h3 className="mb-2">主题</h3>
        <p className="text-muted text-sm mb-2">主题作用于整个站点，包括文章阅读视图。</p>
        <ThemePicker />
      </div>

      <div className="card mb-2">
        <h3 className="mb-1">阅读体验</h3>
        <div className="flex gap-2 mt-2" style={{ alignItems: 'center', flexWrap: 'wrap' }}>
          <span className="text-sm">字号：</span>
          <button className="btn-ghost btn-sm" onClick={() => readerSettings.setFontSize(readerSettings.fontSize - 1)} disabled={readerSettings.fontSize <= 12}>A−</button>
          <span className="text-sm" style={{ minWidth: 48, textAlign: 'center' }}>{readerSettings.fontSize} px</span>
          <button className="btn-ghost btn-sm" onClick={() => readerSettings.setFontSize(readerSettings.fontSize + 1)} disabled={readerSettings.fontSize >= 24}>A+</button>
        </div>
        <div className="flex gap-2 mt-2" style={{ alignItems: 'center' }}>
          <span className="text-sm">字体：</span>
          <button
            className={readerSettings.fontFamily === 'sans' ? 'btn-sm' : 'btn-ghost btn-sm'}
            onClick={() => readerSettings.setFontFamily('sans')}
          >Sans</button>
          <button
            className={readerSettings.fontFamily === 'serif' ? 'btn-sm' : 'btn-ghost btn-sm'}
            onClick={() => readerSettings.setFontFamily('serif')}
            style={{ fontFamily: 'var(--font-serif)' }}
          >Serif</button>
        </div>
        <div className="flex gap-2 mt-2" style={{ alignItems: 'center' }}>
          <label className="text-sm flex gap-1" style={{ alignItems: 'center' }}>
            <input
              type="checkbox"
              style={{ width: 'auto' }}
              checked={readerSettings.summaryOpenByDefault}
              onChange={e => readerSettings.setSummaryOpenByDefault(e.target.checked)}
            />
            默认展开 AI 总结
          </label>
        </div>
        <div className="flex gap-2 mt-2" style={{ alignItems: 'center' }}>
          <label className="text-sm flex gap-1" style={{ alignItems: 'center' }}>
            <input
              type="checkbox"
              style={{ width: 'auto' }}
              checked={readerSettings.confettiEnabled}
              onChange={e => readerSettings.setConfettiEnabled(e.target.checked)}
            />
            阅读完成时显示彩带
          </label>
        </div>
      </div>
    </>
  )
}

export default function SettingsPage({ user, onUserUpdate }: SettingsPageProps) {
  const needsPassword = user?.needs_password === true
  const readerSettings = useReaderSettings()
  const [tab, setTab] = useSettingsTab()
  const [templates, setTemplates] = useState<SummaryTemplate[]>([])
  const [loading, setLoading] = useState(true)

  // Invite codes (admin only)
  const [inviteCodes, setInviteCodes] = useState<InviteCode[]>([])
  const [inviteLoading, setInviteLoading] = useState(false)
  const [inviteCreating, setInviteCreating] = useState(false)
  const [copiedCode, setCopiedCode] = useState('')

  // Password change
  const [oldPassword, setOldPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [pwChanging, setPwChanging] = useState(false)
  const [pwError, setPwError] = useState('')
  const [pwSuccess, setPwSuccess] = useState('')

  const [showNewTemplate, setShowNewTemplate] = useState(false)
  const [newTemplate, setNewTemplate] = useState<Partial<SummaryTemplate>>({
    name: '',
    description: '',
    brief_prompt: '',
    detailed_prompt: '',
    style: 'bullets',
  })
  const [templateSaving, setTemplateSaving] = useState(false)
  const [templateError, setTemplateError] = useState('')

  // Which system templates have their prompts expanded
  const [expandedTemplates, setExpandedTemplates] = useState<Set<number>>(new Set())

  useEffect(() => {
    const load = async () => {
      try {
        const tmpl = await getTemplates()
        setTemplates(tmpl || [])
      } catch {
        // ignore — backend may not have config yet
      } finally {
        setLoading(false)
      }
    }
    load()
  }, [])

  useEffect(() => {
    if (!user?.is_admin) return
    setInviteLoading(true)
    getInviteCodes().then(codes => setInviteCodes(codes || [])).catch(() => {}).finally(() => setInviteLoading(false))
  }, [user])

  const handleCreateInviteCode = async () => {
    setInviteCreating(true)
    try {
      const code = await createInviteCode(72)
      setInviteCodes(prev => [code, ...prev])
    } catch {
      toast.error('创建邀请码失败')
    } finally {
      setInviteCreating(false)
    }
  }

  const handleCopyCode = (code: string) => {
    navigator.clipboard.writeText(code).then(() => {
      setCopiedCode(code)
      setTimeout(() => setCopiedCode(''), 2000)
    })
  }

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault()
    if (newPassword.length < 6) {
      setPwError('新密码至少 6 位')
      return
    }
    setPwChanging(true)
    setPwError('')
    setPwSuccess('')
    try {
      const result = await changePassword(needsPassword ? '' : oldPassword, newPassword)
      onUserUpdate?.(result.user)
      setOldPassword('')
      setNewPassword('')
      setPwSuccess(needsPassword ? '密码已设置' : '密码已修改')
    } catch (err: any) {
      setPwError(err?.response?.data?.error || '修改失败，请重试')
    } finally {
      setPwChanging(false)
    }
  }

  const handleDeleteTemplate = async (id: number) => {
    if (!confirm('确定删除此模板？')) return
    try {
      await deleteTemplate(id)
      setTemplates(prev => prev.filter(t => t.id !== id))
    } catch {
      toast.error('删除失败')
    }
  }

  const handleSetDefault = async (id: number) => {
    try {
      await setDefaultTemplate(id)
      toast.success('已设为默认模板')
    } catch {
      toast.error('设置失败')
    }
  }

  const handleCreateTemplate = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newTemplate.name) {
      setTemplateError('请填写模板名称')
      return
    }
    setTemplateSaving(true)
    setTemplateError('')
    try {
      const created = await createTemplate(newTemplate)
      setTemplates(prev => [...prev, created])
      setNewTemplate({ name: '', description: '', brief_prompt: '', detailed_prompt: '', style: 'bullets' })
      setShowNewTemplate(false)
    } catch {
      setTemplateError('创建失败，请重试')
    } finally {
      setTemplateSaving(false)
    }
  }

  const handleCopySystemTemplate = (t: SummaryTemplate) => {
    setNewTemplate({
      name: `${t.name}（副本）`,
      description: t.description,
      brief_prompt: t.brief_prompt,
      detailed_prompt: t.detailed_prompt,
      style: t.style,
    })
    setShowNewTemplate(true)
    setTimeout(() => {
      document.querySelector<HTMLElement>('[data-new-template-form]')?.scrollIntoView({ behavior: 'smooth' })
    }, 50)
  }

  const toggleExpand = (id: number) => {
    setExpandedTemplates(prev => {
      const next = new Set(prev)
      next.has(id) ? next.delete(id) : next.add(id)
      return next
    })
  }

  if (loading && tab !== 'feedback') return <div className="card">Loading...</div>

  const systemTemplates = templates.filter(t => t.is_system)
  const userTemplates = templates.filter(t => !t.is_system)

  const formatDate = (d: string | null) => d ? new Date(d).toLocaleString('zh-CN') : '永不'

  return (
    <div>
      <h2 className="mb-2">设置</h2>
      <SettingsTabs tab={tab} onTab={setTab} />
      {tab === 'feedback' && <MyFeedbackSection key={user?.id} />}

      {tab === 'appearance' && (
        <AppearanceTab readerSettings={readerSettings} />
      )}

      {tab === 'account' && (
        <>
          {user && <div className="card mb-2"><h3 className="mb-2">昵称</h3><NicknameSetup key={user.id} user={user} onSaved={onUserUpdate || (() => {})} /></div>}
          <AccountLoginMethods/>
          {user && <MobilePushSettings key={user.id} userID={user.id} />}
          {/* 修改密码 */}
          <div className="card mb-2">
            <h3 className="mb-2">{needsPassword ? '设置密码' : '修改密码'}</h3>
            {needsPassword && <p className="text-sm mb-2">登录用户名：{user?.username}。设置密码后，可使用此用户名和密码登录。通过验证码绑定邮箱后，也可使用邮箱和密码登录。</p>}
            <form onSubmit={handleChangePassword}>
              {!needsPassword && <div className="mb-1">
                <input
                  type="password"
                  value={oldPassword}
                  placeholder="当前密码"
                  autoComplete="current-password"
                  onChange={e => setOldPassword(e.target.value)}
                  style={{ width: '100%' }}
                  disabled={pwChanging}
                />
              </div>}
              <div className="mb-2">
                <input
                  type="password"
                  value={newPassword}
                  placeholder="新密码（至少 6 位）"
                  autoComplete="new-password"
                  onChange={e => setNewPassword(e.target.value)}
                  style={{ width: '100%' }}
                  disabled={pwChanging}
                />
              </div>
              {pwError && <div role="alert" className="text-sm mb-1" style={{ color: '#dc2626' }}>{pwError}</div>}
              {pwSuccess && <div className="text-sm mb-1" style={{ color: '#16a34a' }}>{pwSuccess}</div>}
              <button type="submit" disabled={pwChanging || (!needsPassword && !oldPassword) || !newPassword}>
                {pwChanging ? '保存中...' : needsPassword ? '设置密码' : '修改密码'}
              </button>
            </form>
          </div>

          {/* 邀请码管理（仅管理员可见） */}
          {user?.is_admin && (
            <div className="card mb-2">
              <div className="flex-between mb-1">
                <h3>邀请码管理</h3>
                <button onClick={handleCreateInviteCode} disabled={inviteCreating}>
                  {inviteCreating ? '创建中...' : '生成邀请码'}
                </button>
              </div>
              <p className="text-muted text-sm mb-2">最多允许 10 名测试用户注册</p>
              {inviteLoading ? (
                <div className="text-muted text-sm">加载中...</div>
              ) : inviteCodes.length === 0 ? (
                <div className="text-muted text-sm">暂无邀请码，点击"生成邀请码"创建</div>
              ) : (
                <div>
                  {inviteCodes.map(ic => (
                    <div key={ic.id} className="flex-between" style={{ padding: '6px 0', borderBottom: '1px solid var(--border)' }}>
                      <div>
                        <code style={{ fontSize: 14, background: 'var(--code-bg)', padding: '2px 8px', borderRadius: 4 }}>{ic.code}</code>
                        <span className="text-muted text-sm" style={{ marginLeft: 8 }}>
                          {ic.used_by ? <span style={{ color: '#16a34a' }}>已使用</span> : <span style={{ color: 'var(--accent)' }}>未使用</span>}
                        </span>
                        <span className="text-muted text-sm" style={{ marginLeft: 8 }}>
                          过期：{formatDate(ic.expires_at)}
                        </span>
                      </div>
                      {!ic.used_by && (
                        <button className="secondary" style={{ fontSize: 12, padding: '2px 10px' }} onClick={() => handleCopyCode(ic.code)}>
                          {copiedCode === ic.code ? '已复制！' : '复制'}
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </>
      )}

      {tab === 'ai' && (
        <>
          <LocalAISettings />

          {/* 摘要模板区域 */}
          <div className="card">
            <div className="flex-between mb-2">
              <h3>摘要模板</h3>
              <button onClick={() => setShowNewTemplate(prev => !prev)}>
                {showNewTemplate ? '取消' : '新建模板'}
              </button>
            </div>

            {/* 新建模板表单 */}
            {showNewTemplate && (
              <form data-new-template-form onSubmit={handleCreateTemplate} className="card mb-2" style={{ background: 'var(--surface)' }}>
                <h4 className="mb-1">新建模板</h4>

                <div className="mb-1">
                  <label className="text-sm text-bold">名称 *</label>
                  <input
                    type="text"
                    value={newTemplate.name}
                    onChange={e => setNewTemplate(prev => ({ ...prev, name: e.target.value }))}
                    style={{ width: '100%', marginTop: 4 }}
                  />
                </div>

                <div className="mb-1">
                  <label className="text-sm text-bold">描述</label>
                  <input
                    type="text"
                    value={newTemplate.description}
                    onChange={e => setNewTemplate(prev => ({ ...prev, description: e.target.value }))}
                    style={{ width: '100%', marginTop: 4 }}
                  />
                </div>

                <div className="mb-1">
                  <label className="text-sm text-bold">风格</label>
                  <select
                    value={newTemplate.style}
                    onChange={e => setNewTemplate(prev => ({ ...prev, style: e.target.value }))}
                    style={{ width: '100%', marginTop: 4 }}
                  >
                    {STYLE_OPTIONS.map(opt => (
                      <option key={opt.value} value={opt.value}>{opt.label}</option>
                    ))}
                  </select>
                </div>

                <PromptField
                  label="简短摘要 Prompt"
                  value={newTemplate.brief_prompt || ''}
                  onChange={v => setNewTemplate(prev => ({ ...prev, brief_prompt: v }))}
                  rows={3}
                />

                <PromptField
                  label="详细摘要 Prompt"
                  value={newTemplate.detailed_prompt || ''}
                  onChange={v => setNewTemplate(prev => ({ ...prev, detailed_prompt: v }))}
                  rows={4}
                />

                {templateError && <div className="text-sm mb-1" style={{ color: '#dc2626' }}>{templateError}</div>}

                <button type="submit" disabled={templateSaving}>
                  {templateSaving ? '创建中...' : '创建模板'}
                </button>
              </form>
            )}

            {/* 系统模板 */}
            {systemTemplates.length > 0 && (
              <div className="mb-2">
                <div className="text-sm text-muted mb-1" style={{ fontWeight: 600 }}>系统模板</div>
                {systemTemplates.map(t => (
                  <div key={t.id} style={{ padding: '8px 0', borderBottom: '1px solid var(--border)' }}>
                    <div className="flex-between">
                      <div>
                        <span className="text-bold text-sm">{t.name}</span>
                        {t.style && (
                          <span className="text-sm" style={{ marginLeft: 8, padding: '2px 8px', background: '#e0f2fe', borderRadius: 4, color: '#0369a1' }}>
                            {STYLE_OPTIONS.find(o => o.value === t.style)?.label || t.style}
                          </span>
                        )}
                        {t.description && <div className="text-muted text-sm mt-1">{t.description}</div>}
                      </div>
                      <div className="flex gap-1">
                        <button className="secondary" style={{ fontSize: 12, padding: '2px 8px' }} onClick={() => toggleExpand(t.id)}>
                          {expandedTemplates.has(t.id) ? '收起' : '查看'}
                        </button>
                        <button className="secondary" style={{ fontSize: 12, padding: '2px 8px' }} onClick={() => handleCopySystemTemplate(t)}>
                          复制
                        </button>
                        <button className="secondary" onClick={() => handleSetDefault(t.id)}>设为默认</button>
                      </div>
                    </div>
                    {expandedTemplates.has(t.id) && (
                      <div style={{ marginTop: 8, padding: 10, background: 'var(--surface)', borderRadius: 6, border: '1px solid var(--border)' }}>
                        {t.brief_prompt && (
                          <div className="mb-2">
                            <div className="text-sm text-bold text-muted" style={{ marginBottom: 4 }}>简短摘要 Prompt：</div>
                            <pre style={{ whiteSpace: 'pre-wrap', fontSize: 12, margin: 0, color: 'var(--fg)', lineHeight: 1.5 }}>{t.brief_prompt}</pre>
                          </div>
                        )}
                        {t.detailed_prompt && (
                          <div>
                            <div className="text-sm text-bold text-muted" style={{ marginBottom: 4 }}>详细摘要 Prompt：</div>
                            <pre style={{ whiteSpace: 'pre-wrap', fontSize: 12, margin: 0, color: 'var(--fg)', lineHeight: 1.5 }}>{t.detailed_prompt}</pre>
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}

            {/* 用户自定义模板 */}
            <div>
              <div className="text-sm text-muted mb-1" style={{ fontWeight: 600 }}>自定义模板</div>
              {userTemplates.length === 0 ? (
                <div className="text-muted text-sm">暂无自定义模板</div>
              ) : (
                userTemplates.map(t => (
                  <div key={t.id} className="flex-between" style={{ padding: '8px 0', borderBottom: '1px solid var(--border)' }}>
                    <div>
                      <span className="text-bold text-sm">{t.name}</span>
                      {t.style && (
                        <span className="text-sm" style={{ marginLeft: 8, padding: '2px 8px', background: '#fef9c3', borderRadius: 4, color: '#854d0e' }}>
                          {STYLE_OPTIONS.find(o => o.value === t.style)?.label || t.style}
                        </span>
                      )}
                      {t.description && <div className="text-muted text-sm mt-1">{t.description}</div>}
                    </div>
                    <div className="flex gap-1">
                      <button className="secondary" onClick={() => handleSetDefault(t.id)}>设为默认</button>
                      <button className="secondary" onClick={() => handleDeleteTemplate(t.id)}>删除</button>
                    </div>
                  </div>
                ))
              )}
            </div>
          </div>
        </>
      )}

      {tab === 'tools' && (
        <>
          {/* 工具入口 */}
          <div className="card mb-2">
            <h3 className="mb-1">工具</h3>
            <p className="text-muted text-sm mb-2">订阅源治理与阅读行为分析</p>
            <Link to="/feeds/health">📊 Feed 健康度面板 →</Link>
          </div>

          {/* 浏览器抓取（bookmarklet） */}
          <BookmarkletSection />

          {/* Chrome 扩展 */}
          <ExtensionSection />

          {/* 备份与恢复（仅管理员可见） */}
          <BackupSection isAdmin={!!user?.is_admin} />
        </>
      )}
    </div>
  )
}
