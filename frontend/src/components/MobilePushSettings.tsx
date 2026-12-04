import { useEffect, useState } from 'react'
import { api, getUser } from '../api/client'
import { clearMobilePushEnrollment, closeMobilePushNotifications, isInstalledApp, prepareMobilePush, setMobilePushEnrollment, supportsMobilePush } from '../utils/mobilePushDevice'

const settingsPath = '/settings/mobile-push'
type Preferences = { frequency: 'daily_1' | 'daily_2' | 'every_3h'; quiet_hours_enabled: boolean; quiet_start_hour: number; quiet_end_hour: number }
const defaults: Preferences = { frequency: 'daily_2', quiet_hours_enabled: true, quiet_start_hour: 22, quiet_end_hour: 8 }

function decodePublicKey(key: string): ArrayBuffer {
  const raw = atob(key.replace(/-/g, '+').replace(/_/g, '/'))
  const bytes = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
  return bytes.buffer
}

export default function MobilePushSettings({ userID }: { userID: number }) {
  const supported = supportsMobilePush()
  const [device, setDevice] = useState<{ registration: ServiceWorkerRegistration; key: ArrayBuffer }>()
  const [subscription, setSubscription] = useState<PushSubscription | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  const [preferences, setPreferences] = useState<Preferences>(defaults)
  const [saved, setSaved] = useState('')

  useEffect(() => {
    if (!supported) return
    let cancelled = false
    const load = async () => {
      const registration = await prepareMobilePush()
      let current = await registration.pushManager.getSubscription()
      const { data } = await api.post<{ active: boolean; public_key: string } & Preferences>(settingsPath + '/status', {
        endpoint: current?.endpoint,
      })
      if (cancelled) return
      if (current && !data.active) {
        await current.unsubscribe()
        current = null
      }
      if (cancelled) return
      if (current) setMobilePushEnrollment(userID)
      else await clearMobilePushEnrollment()
      if (cancelled) return
      setPreferences({ frequency: data.frequency ?? defaults.frequency, quiet_hours_enabled: data.quiet_hours_enabled ?? true, quiet_start_hour: data.quiet_start_hour ?? 22, quiet_end_hour: data.quiet_end_hour ?? 8 })
      setSubscription(current)
      setDevice({ registration, key: decodePublicKey(data.public_key) })
    }
    void load().catch(() => {
      if (!cancelled) setError('无法读取通知设置，请重试。')
    })
    return () => { cancelled = true }
  }, [supported, userID, reload])

  async function toggle() {
    if (!device || busy) return
    setBusy(true)
    setError('')
    setSaved('')
    try {
      if (subscription) {
        await api.delete(settingsPath, { data: { endpoint: subscription.endpoint } })
        setSubscription(null)
        await clearMobilePushEnrollment()
        await subscription.unsubscribe().catch(() => {})
        await closeMobilePushNotifications(device.registration).catch(() => {})
      } else {
        // Start subscribe from the click handler so the browser can request permission.
        const next = await device.registration.pushManager.subscribe({
          userVisibleOnly: true,
          applicationServerKey: device.key,
        })
        try {
          if (getUser()?.id !== userID) throw new Error('Account changed')
          await api.put(settingsPath, { ...next.toJSON(), ...preferences })
          if (getUser()?.id !== userID) throw new Error('Account changed')
        } catch (err) {
          await next.unsubscribe().catch(() => {})
          throw err
        }
        setSubscription(next)
        setMobilePushEnrollment(userID)
      }
    } catch {
      setError(Notification.permission === 'denied'
        ? '系统通知已关闭，请在手机设置中允许 RSS Pal 通知。'
        : '无法更新通知设置，请重试。')
    } finally {
      setBusy(false)
    }
  }

  function changePreferences(next: Partial<Preferences>) {
    setPreferences(current => ({ ...current, ...next }))
    setSaved('')
    setError('')
  }

  async function savePreferences() {
    if (!subscription || busy) return
    setBusy(true)
    setSaved('')
    setError('')
    try {
      await api.patch(settingsPath + '/preferences', { endpoint: subscription.endpoint, ...preferences })
      setSaved('通知偏好已保存。')
    } catch {
      setError('无法保存通知偏好，请检查免打扰时间是否覆盖所有推送时段，然后重试。')
    } finally { setBusy(false) }
  }

  return (
    <section className="card mb-2">
      <h3 className="mb-2">新文章通知</h3>
      {supported ? (
        <>
          <p className="text-sm mb-2">有新增未读时定时汇总，点击通知直达最新文章。支持数字角标的设备会显示总未读数。</p>
          <fieldset disabled={busy || !device} style={{ border: 0, padding: 0 }}>
            <label className="text-sm">推送频率
              <select aria-label="推送频率" value={preferences.frequency} onChange={event => changePreferences({ frequency: event.target.value as Preferences['frequency'] })}>
                <option value="daily_2">每天 2 次（09:00、20:00，推荐）</option>
                <option value="daily_1">每天 1 次（09:00）</option>
                <option value="every_3h">每 3 小时汇总</option>
              </select>
            </label>
            <label className="text-sm" style={{ display: 'block', margin: '12px 0' }}>
              <input type="checkbox" checked={preferences.quiet_hours_enabled} onChange={event => changePreferences({ quiet_hours_enabled: event.target.checked })} /> 夜间免打扰
            </label>
            {preferences.quiet_hours_enabled && <div className="text-sm mb-2">
              北京时间 <select aria-label="免打扰开始时间" value={preferences.quiet_start_hour} onChange={event => changePreferences({ quiet_start_hour: Number(event.target.value) })}>{Array.from({ length: 24 }, (_, hour) => <option key={hour} value={hour}>{String(hour).padStart(2, '0')}:00</option>)}</select>
              {' – '}<select aria-label="免打扰结束时间" value={preferences.quiet_end_hour} onChange={event => changePreferences({ quiet_end_hour: Number(event.target.value) })}>{Array.from({ length: 24 }, (_, hour) => <option key={hour} value={hour}>{String(hour).padStart(2, '0')}:00</option>)}</select> 不打扰（起止相同时不静音）
            </div>}
            {subscription ? <button className="btn btn-sm mb-2" type="button" onClick={() => void savePreferences()}>保存通知偏好</button> : <p className="text-sm mb-2">开启通知时会保存以上偏好。</p>}
          </fieldset>
          {saved && <p className="text-sm mb-2" role="status">{saved}</p>}
          {error && <p className="text-sm mb-2" role="alert">{error}</p>}
          {error && !device
            ? <button className="btn btn-sm" type="button" onClick={() => { setError(''); setReload(value => value + 1) }}>重试</button>
            : <button className="btn btn-sm" type="button" disabled={busy || !device} onClick={() => void toggle()}>
                {busy ? '正在更新…' : !device ? '正在读取…' : subscription ? '关闭此设备通知' : '开启此设备通知'}
              </button>}
        </>
      ) : (
        <p className="text-sm">{isInstalledApp()
          ? '当前浏览器或系统不支持网页推送。'
          : '在手机浏览器把 RSS Pal 添加到主屏幕，再从图标打开，即可设置通知。'}</p>
      )}
    </section>
  )
}
