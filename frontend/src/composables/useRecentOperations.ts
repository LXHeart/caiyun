import { onMounted, onScopeDispose, ref } from 'vue'
import { getRecentOperations } from '@/api/operation'
import type { OperationResponse } from '@/api/response'
import { isOperationUpdatedMessage, wsClient, type WsMessage } from '@/api/websocket'

export type ActivityOperation = Pick<OperationResponse, 'operation_id' | 'type' | 'status'> & Partial<OperationResponse>
export const operationNames: Record<string, string> = {
  'account.task.execute': '云盘日常任务', 'account.tasks.batch': '批量账号任务',
  'exchange.task.execute': '云朵兑换', 'exchange.tasks.batch': '批量兑换',
  'exchange.immediate': '立即兑换', 'exchange.monthly.execute': '每月兑换'
}
export const operationStatuses: Record<string, string> = { queued: '排队中', running: '执行中', succeeded: '已完成', failed: '执行失败', canceled: '已取消' }
export const isOperationBusy = (item: ActivityOperation) => ['queued', 'running'].includes(item.status)

// Reconcile against durable server state on mount and periodically. Realtime
// delivery alone cannot recover a request event missed during navigation.
export function useRecentOperations() {
  const operations = ref<ActivityOperation[]>([])
  const error = ref('')
  let stopped = false
  let fetching = false
  let timer: ReturnType<typeof setTimeout> | undefined
  const accept = (incoming: ActivityOperation) => {
    if (stopped || !incoming?.operation_id || !incoming.type || !incoming.status) return
    const previous = operations.value.find(item => item.operation_id === incoming.operation_id)
    if (previous && previous.updated_at && incoming.updated_at && Date.parse(incoming.updated_at) < Date.parse(previous.updated_at)) return
    if (previous && !isOperationBusy(previous) && isOperationBusy(incoming) && (!incoming.updated_at || previous.updated_at === incoming.updated_at)) return
    if (previous) Object.assign(previous, incoming)
    else operations.value.unshift({ ...incoming })
    operations.value.sort((a, b) => Number(isOperationBusy(b)) - Number(isOperationBusy(a)) || Date.parse(b.created_at || b.queued_at || '') - Date.parse(a.created_at || a.queued_at || ''))
    operations.value = operations.value.slice(0, 20)
  }
  const refresh = async () => {
    if (stopped || fetching) return
    fetching = true
    try {
      const items = await getRecentOperations()
      if (stopped) return
      items.forEach(accept)
      error.value = ''
    } catch {
      if (!stopped) error.value = '后台任务状态暂时无法更新，请稍后刷新'
    } finally { fetching = false }
  }
  const tick = async () => {
    await refresh()
    if (!stopped) timer = setTimeout(() => { void tick() }, 5000)
  }
  const onMessage = (message: WsMessage) => { if (isOperationUpdatedMessage(message)) accept(message.data) }
  const onQueued = (event: Event) => accept((event as CustomEvent<ActivityOperation>).detail)
  const clear = () => { operations.value = []; error.value = ''; stopped = true; if (timer) clearTimeout(timer) }
  onMounted(() => {
    wsClient.on('operation.updated', onMessage)
    window.addEventListener('caiyun:operation', onQueued)
    window.addEventListener('auth:clear', clear)
    void tick()
  })
  onScopeDispose(() => {
    clear()
    wsClient.off('operation.updated', onMessage)
    window.removeEventListener('caiyun:operation', onQueued)
    window.removeEventListener('auth:clear', clear)
  })
  return { operations, error, refresh }
}
