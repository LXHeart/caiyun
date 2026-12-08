import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getAccounts, type Account } from '@/api/account'
import { updateProducts } from '@/api/exchange'
import ProductSyncPanel from './ProductSyncPanel.vue'

vi.mock('@/api/account', () => ({ getAccounts: vi.fn() }))
vi.mock('@/api/exchange', () => ({ updateProducts: vi.fn() }))
describe('explicit product catalog synchronization', () => {
  let wrapper: VueWrapper
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(getAccounts).mockResolvedValue({ accounts: [{ id: 7, phone: '13800138000', is_active: true }, { id: 8, phone: '13800138001', is_active: false }] as Account[], total: 2, page: 1, page_size: 100 })
    vi.mocked(updateProducts).mockResolvedValue({ code: 200, message: '', data: { account_id: 7, count: 58 } })
    wrapper = mount(ProductSyncPanel, { global: { stubs: {
      ElSelect: { template: '<select><slot /></select>' }, ElOption: { props: ['label', 'value'], template: '<option :value="value">{{ label }}</option>' },
      ElButton: { props: ['loading', 'disabled'], emits: ['click'], template: '<button :disabled="disabled || loading" @click="$emit(\'click\')"><slot /></button>' }
    } } })
  })
  afterEach(() => wrapper.unmount())
  it('uses an active own account only after explicit click and refreshes the gallery', async () => {
    await flushPromises()
    expect(getAccounts).toHaveBeenCalledWith(1, 100)
    expect(updateProducts).not.toHaveBeenCalled()
    expect(wrapper.findAll('option')).toHaveLength(1)
    expect(wrapper.text()).toContain('138****8000')
    await wrapper.get('button').trigger('click'); await flushPromises()
    expect(updateProducts).toHaveBeenCalledWith(7)
    expect(wrapper.text()).toContain('已同步 58 个商品')
    expect(wrapper.emitted('synced')).toHaveLength(1)
  })
  it('does not duplicate an in-flight request or claim success on failure', async () => {
    let reject!: (reason: Error) => void
    vi.mocked(updateProducts).mockReturnValue(new Promise((_, r) => { reject = r }))
    await flushPromises(); await wrapper.get('button').trigger('click'); await wrapper.get('button').trigger('click')
    expect(updateProducts).toHaveBeenCalledOnce()
    reject(new Error('private-token')); await flushPromises()
    expect(wrapper.text()).toContain('商品同步未完成')
    expect(wrapper.text()).not.toContain('private-token')
    expect(wrapper.emitted('synced')).toBeUndefined()
  })
})
