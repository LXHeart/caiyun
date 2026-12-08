import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getRecentOperations } from '@/api/operation'
import type { OperationResponse } from '@/api/response'
import { useRecentOperations } from './useRecentOperations'

vi.mock('@/api/operation', () => ({ getRecentOperations: vi.fn() }))
vi.mock('@/api/websocket', () => ({ wsClient: { on: vi.fn(), off: vi.fn() }, isOperationUpdatedMessage: () => false }))
const item = (status = 'running', updated = '2026-12-08T16:00:00+08:00') => ({ operation_id: 'one', type: 'account.task.execute', status, updated_at: updated, queued_at: updated, created_at: updated, attempt_count: 1 } as OperationResponse)
describe('durable recent operations', () => {
  let wrapper: VueWrapper
  let state: ReturnType<typeof useRecentOperations>
  const start = () => { wrapper = mount(defineComponent({ setup() { state = useRecentOperations(); return () => h('div') } })) }
  beforeEach(() => { vi.useFakeTimers(); vi.clearAllMocks(); vi.mocked(getRecentOperations).mockResolvedValue([item()]) })
  afterEach(() => { wrapper?.unmount(); vi.useRealTimers() })
  it('restores running jobs on reload and reaches terminal state without a realtime event', async () => {
    start(); await flushPromises()
    expect(state.operations.value[0].status).toBe('running')
    vi.mocked(getRecentOperations).mockResolvedValue([item('failed', '2026-12-08T16:01:00+08:00')])
    await vi.advanceTimersByTimeAsync(5000)
    expect(state.operations.value[0].status).toBe('failed')
    window.dispatchEvent(new CustomEvent('caiyun:operation', { detail: item() }))
    window.dispatchEvent(new CustomEvent('caiyun:operation', { detail: { operation_id: 'one', type: 'account.task.execute', status: 'queued' } }))
    expect(state.operations.value[0].status).toBe('failed')
  })
  it('keeps known state on poll failure and recovers', async () => {
    start(); await flushPromises()
    vi.mocked(getRecentOperations).mockRejectedValueOnce(new Error('private-token'))
    await vi.advanceTimersByTimeAsync(5000)
    expect(state.operations.value).toHaveLength(1)
    expect(state.error.value).toContain('暂时无法更新')
    expect(state.error.value).not.toContain('private-token')
    await vi.advanceTimersByTimeAsync(5000)
    expect(state.error.value).toBe('')
  })
  it('clears on logout and ignores an outstanding response', async () => {
    let resolve!: (value: OperationResponse[]) => void
    vi.mocked(getRecentOperations).mockReturnValue(new Promise(r => { resolve = r }))
    start(); window.dispatchEvent(new Event('auth:clear'))
    resolve([item()]); await flushPromises(); await vi.advanceTimersByTimeAsync(15000)
    expect(state.operations.value).toEqual([])
    expect(getRecentOperations).toHaveBeenCalledOnce()
  })
  it('stops polling when unmounted', async () => {
    start(); await flushPromises(); wrapper.unmount()
    await vi.advanceTimersByTimeAsync(15000)
    expect(getRecentOperations).toHaveBeenCalledOnce()
  })
})
