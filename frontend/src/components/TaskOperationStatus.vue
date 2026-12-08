<template>
  <section
    v-if="operations.length || error"
    class="operation-status"
    aria-label="最近后台任务"
  >
    <h2>后台执行状态</h2>
    <p
      v-if="error"
      role="alert"
    >
      {{ error }}
    </p>
    <p
      v-if="operations.some(isOperationBusy)"
      role="status"
    >
      任务正在后台执行，每完成一个任务就会更新下方记录。整批任务可能需要较长时间，请勿重复点击执行。
    </p>
    <div
      v-for="item in operations.slice(0, 5)"
      :key="item.operation_id"
      class="operation-row"
    >
      <span>{{ operationNames[item.type] || '后台任务' }}<small v-if="item.account_id"> · 账号 #{{ item.account_id }}</small></span>
      <strong>{{ operationStatuses[item.status] || item.status }}</strong>
      <time>{{ displayTime(item.started_at || item.queued_at) }}</time>
      <p v-if="item.error_summary">
        {{ item.error_summary }}
      </p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useRecentOperations, operationNames, operationStatuses, isOperationBusy } from '@/composables/useRecentOperations'
const { operations, error } = useRecentOperations()
const displayTime = (value?: string | null) => value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : ''
</script>

<style scoped>
.operation-status { padding: 16px; margin-bottom: 18px; border: 1px solid #d9ecff; border-radius: 12px; background: #f5faff; }
h2 { margin: 0 0 8px; font-size: 15px; }
p { font-size: 13px; line-height: 1.6; color: #606266; }
.operation-row { display: flex; gap: 12px; flex-wrap: wrap; padding: 10px 0; border-top: 1px solid #e4e7ed; font-size: 13px; }
.operation-row p { width: 100%; margin: 0; }
.operation-row time { color: #73767a; }
</style>
