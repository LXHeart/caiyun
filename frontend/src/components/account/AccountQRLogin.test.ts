import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AccountQRLogin from './AccountQRLogin.vue'
import { createQRLogin, pollQRLogin, cancelQRLogin, type QRLoginStatus } from '@/api/account-qr'

vi.mock('@/api/account-qr', () => ({ createQRLogin: vi.fn(), pollQRLogin: vi.fn(), cancelQRLogin: vi.fn() }))
const status = (state: QRLoginStatus['status'] = 'waiting'): QRLoginStatus => ({
  session_id: 'a'.repeat(32), status: state, message: state === 'scanned' ? '已扫码，请在手机端确认登录' : '等待扫码',
  expires_at: new Date(Date.now() + 300_000).toISOString(), poll_after: 3, account_id: state === 'completed' ? 7 : 0,
  image: 'data:image/png;base64,aW1hZ2U='
})
const response = (data: QRLoginStatus) => ({ code: 200, message: '', data })
describe('official APP QR login lifecycle', () => {
  let wrapper: VueWrapper
  beforeEach(() => {
    vi.useFakeTimers(); vi.clearAllMocks()
    vi.mocked(createQRLogin).mockResolvedValue(response(status()))
    vi.mocked(pollQRLogin).mockResolvedValue(response(status()))
    vi.mocked(cancelQRLogin).mockResolvedValue(response(status('cancelled')))
    wrapper = mount(AccountQRLogin, { props: { enabled: true } })
  })
  afterEach(() => { wrapper.unmount(); vi.useRealTimers() })
  async function generate() {
    await wrapper.get('input[placeholder="请输入扫码账号的手机号"]').setValue('13800138000')
    await wrapper.get('form').trigger('submit'); await flushPromises()
  }
  it('binds the expected phone, waits for mobile confirmation, then emits success once', async () => {
    await generate()
    expect(createQRLogin).toHaveBeenCalledWith({ phone: '13800138000', force: false, remark: '' })
    expect(wrapper.get('img').attributes('src')).toMatch(/^data:image\/png;base64,/)
    vi.mocked(pollQRLogin).mockResolvedValueOnce(response(status('scanned')))
    await vi.advanceTimersByTimeAsync(3000)
    expect(wrapper.text()).toContain('请在手机端确认登录')
    expect(wrapper.emitted('completed')).toBeUndefined()
    vi.mocked(pollQRLogin).mockResolvedValueOnce(response(status('completed')))
    await vi.advanceTimersByTimeAsync(3000)
    expect(wrapper.emitted('completed')).toHaveLength(1)
    expect(wrapper.find('img').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(10000)
    expect(pollQRLogin).toHaveBeenCalledTimes(2)
  })
  it('cancels on closing the panel and ignores a late successful poll', async () => {
    let resolve!: (v: ReturnType<typeof response>) => void
    vi.mocked(pollQRLogin).mockReturnValue(new Promise(r => { resolve = r }))
    await generate(); await vi.advanceTimersByTimeAsync(3000)
    wrapper.unmount()
    expect(cancelQRLogin).toHaveBeenCalledWith('a'.repeat(32))
    resolve(response(status('completed'))); await flushPromises()
    expect(wrapper.emitted('completed')).toBeUndefined()
  })
  it('cancels a create response arriving after the panel closes', async () => {
    let resolve!: (v: ReturnType<typeof response>) => void
    vi.mocked(createQRLogin).mockReturnValue(new Promise(r => { resolve = r }))
    await generate(); wrapper.unmount()
    resolve(response(status())); await flushPromises()
    expect(cancelQRLogin).toHaveBeenCalledWith('a'.repeat(32))
    expect(pollQRLogin).not.toHaveBeenCalled()
  })
  it('expires locally and removes the QR image', async () => {
    const expiring = status(); expiring.expires_at = new Date(Date.now() + 2000).toISOString()
    vi.mocked(createQRLogin).mockResolvedValue(response(expiring))
    await generate(); await vi.advanceTimersByTimeAsync(2000)
    expect(wrapper.text()).toContain('二维码已过期')
    expect(wrapper.find('img').exists()).toBe(false)
    expect(pollQRLogin).not.toHaveBeenCalled()
    expect(cancelQRLogin).toHaveBeenCalledOnce()
  })
  it('does not retry an ambiguous poll or expose an upstream error', async () => {
    vi.mocked(pollQRLogin).mockRejectedValue(new Error('fixture-private-token'))
    await generate(); await vi.advanceTimersByTimeAsync(9000)
    expect(pollQRLogin).toHaveBeenCalledOnce()
    expect(wrapper.text()).toContain('先检查账号列表')
    expect(wrapper.text()).not.toContain('fixture-private-token')
  })
  it('waits after throttling without generating another challenge', async () => {
    vi.mocked(pollQRLogin).mockRejectedValueOnce({ response: { status: 429 } })
    await generate(); await vi.advanceTimersByTimeAsync(6000)
    expect(pollQRLogin).toHaveBeenCalledTimes(2)
    expect(createQRLogin).toHaveBeenCalledOnce()
  })
  it('cancels explicitly and stops polling', async () => {
    await generate()
    await wrapper.findAll('button').find(b => b.text() === '取消扫码')!.trigger('click')
    await flushPromises(); await vi.advanceTimersByTimeAsync(9000)
    expect(cancelQRLogin).toHaveBeenCalledOnce()
    expect(pollQRLogin).not.toHaveBeenCalled()
    expect(wrapper.find('img').exists()).toBe(false)
  })
  it('closes a malformed challenge instead of polling it', async () => {
    vi.mocked(createQRLogin).mockResolvedValue(response({ ...status(), image: 'https://example.invalid/qr.png' }))
    await generate(); await vi.advanceTimersByTimeAsync(9000)
    expect(cancelQRLogin).toHaveBeenCalledWith('a'.repeat(32))
    expect(pollQRLogin).not.toHaveBeenCalled()
    expect(wrapper.find('img').exists()).toBe(false)
  })
  it('does not create a challenge when capability is disabled', async () => {
    await wrapper.setProps({ enabled: false })
    await generate()
    expect(createQRLogin).not.toHaveBeenCalled()
  })
})
