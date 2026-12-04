import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import MobilePushSettings from './MobilePushSettings'
import { api } from '../api/client'
import { prepareMobilePush, supportsMobilePush } from '../utils/mobilePushDevice'
vi.mock('../api/client', () => ({ api: { post: vi.fn(), put: vi.fn(), patch: vi.fn(), delete: vi.fn() }, getUser: () => ({ id: 7 }) }))
vi.mock('../utils/mobilePushDevice', () => ({ supportsMobilePush: vi.fn(() => true), prepareMobilePush: vi.fn(), isInstalledApp: () => false, clearMobilePushEnrollment: vi.fn(), closeMobilePushNotifications: vi.fn(), setMobilePushEnrollment: vi.fn() }))
const defaults = { frequency: 'daily_2', quiet_hours_enabled: true, quiet_start_hour: 22, quiet_end_hour: 8 }
const subscription = { endpoint: 'https://web.push.apple.com/test', unsubscribe: vi.fn(), toJSON: () => ({ endpoint: 'https://web.push.apple.com/test', keys: {} }) }
beforeEach(() => {
  vi.mocked(supportsMobilePush).mockReturnValue(true)
  vi.mocked(api.post).mockReset().mockResolvedValue({ data: { active: true, public_key: 'AQID', ...defaults } })
  vi.mocked(api.patch).mockReset().mockResolvedValue({ data: defaults })
  vi.mocked(api.put).mockReset().mockResolvedValue({ data: {} })
  vi.mocked(prepareMobilePush).mockResolvedValue({ pushManager: { getSubscription: vi.fn().mockResolvedValue(subscription), subscribe: vi.fn().mockResolvedValue(subscription) } } as unknown as ServiceWorkerRegistration)
})
async function ready() { render(<MobilePushSettings userID={7} />); await waitFor(() => expect((screen.getByLabelText('推送频率') as HTMLSelectElement).closest('fieldset')?.disabled).toBe(false)) }
it('loads server preferences and saves cadence with inline success', async () => {
  await ready()
  expect((screen.getByLabelText('推送频率') as HTMLSelectElement).value).toBe('daily_2')
  expect((screen.getByLabelText('夜间免打扰') as HTMLInputElement).checked).toBe(true)
  fireEvent.change(screen.getByLabelText('推送频率'), { target: { value: 'daily_1' } })
  fireEvent.change(screen.getByLabelText('免打扰开始时间'), { target: { value: '23' } })
  fireEvent.click(screen.getByText('保存通知偏好'))
  await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/settings/mobile-push/preferences', { endpoint: subscription.endpoint, ...defaults, frequency: 'daily_1', quiet_start_hour: 23 }))
  expect((await screen.findByRole('status')).textContent).toContain('已保存')
})
it('shows save failures without a false saved message and permits retry', async () => {
  vi.mocked(api.patch).mockRejectedValueOnce(new Error('offline')); await ready()
  fireEvent.click(screen.getByText('保存通知偏好'))
  expect((await screen.findByRole('alert')).textContent).toContain('无法保存')
  expect(screen.queryByRole('status')).toBeNull()
  fireEvent.click(screen.getByText('保存通知偏好'))
  expect((await screen.findByRole('status')).textContent).toContain('已保存')
})
it('can turn quiet hours off and persist false', async () => {
  await ready(); fireEvent.click(screen.getByLabelText('夜间免打扰'))
  expect(screen.queryByLabelText('免打扰开始时间')).toBeNull()
  fireEvent.click(screen.getByText('保存通知偏好'))
  await waitFor(() => expect(api.patch).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ quiet_hours_enabled: false })))
})
it('includes chosen preferences when enrolling a new device', async () => {
  vi.mocked(api.post).mockResolvedValue({ data: { active: false, public_key: 'AQID', ...defaults } })
  vi.mocked(prepareMobilePush).mockResolvedValue({ pushManager: { getSubscription: vi.fn().mockResolvedValue(null), subscribe: vi.fn().mockResolvedValue(subscription) } } as unknown as ServiceWorkerRegistration)
  await ready(); fireEvent.change(screen.getByLabelText('推送频率'), { target: { value: 'daily_1' } })
  fireEvent.click(screen.getByText('开启此设备通知'))
  await waitFor(() => expect(api.put).toHaveBeenCalledWith('/settings/mobile-push', { ...subscription.toJSON(), ...defaults, frequency: 'daily_1' }))
})
it('offers installation instructions on unsupported devices', () => {
  vi.mocked(supportsMobilePush).mockReturnValue(false); render(<MobilePushSettings userID={7} />)
  expect(screen.getByText(/添加到主屏幕/)).toBeTruthy()
  expect(screen.queryByLabelText('推送频率')).toBeNull()
})
