<template>
  <div class="product-sync">
    <div><strong>从移动云盘同步商品</strong><p>首次使用需要同步商品目录；此操作不会兑换商品或消耗云朵。</p></div>
    <el-select
      v-model="selected"
      aria-label="商品同步账号"
      placeholder="选择云盘账号"
      :disabled="busy || loading"
    >
      <el-option
        v-for="account in accounts"
        :key="account.id"
        :value="account.id"
        :label="mask(account.phone)"
      />
    </el-select>
    <el-button
      type="primary"
      :loading="busy"
      :disabled="!selected || loading"
      @click="sync"
    >
      同步商品
    </el-button>
    <p
      v-if="message"
      role="status"
    >
      {{ message }}
    </p>
    <p v-if="!loading && !accounts.length && !message">
      请先在账号管理添加并登录一个云盘账号。
    </p>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { getAccounts, type Account } from '@/api/account'
import { updateProducts } from '@/api/exchange'
const emit = defineEmits<{ synced: [] }>()
const accounts = ref<Account[]>([])
const selected = ref<number>()
const loading = ref(true)
const busy = ref(false)
const message = ref('')
let disposed = false
const mask = (phone: string) => phone.replace(/^(\d{3})\d{4}(\d{4})$/, '$1****$2')
onMounted(async () => {
  try {
    const data = await getAccounts(1, 100)
    if (disposed) return
    accounts.value = data.accounts.filter(account => account.is_active)
    selected.value = accounts.value[0]?.id
  } catch { if (!disposed) message.value = '账号加载失败，请刷新页面后重试' }
  finally { if (!disposed) loading.value = false }
})
async function sync() {
  if (busy.value || !selected.value || disposed) return
  busy.value = true
  message.value = ''
  try {
    const result = await updateProducts(selected.value)
    if (disposed) return
    if (!result.data || !Number.isFinite(result.data.count)) throw new Error('invalid sync result')
    message.value = `已同步 ${result.data.count} 个商品`
    emit('synced')
  } catch { if (!disposed) message.value = '商品同步未完成，请检查账号登录状态后重试' }
  finally { if (!disposed) busy.value = false }
}
onUnmounted(() => { disposed = true })
</script>

<style scoped>
.product-sync { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; padding: 16px; margin-bottom: 18px; border: 1px solid #d9ecff; border-radius: 12px; background: #f5faff; }
.product-sync > div:first-child { flex: 1 1 260px; }
.product-sync :deep(.el-select) { width: 180px; }
strong { font-size: 14px; }
p { font-size: 13px; color: #606266; line-height: 1.6; margin: 6px 0 0; }
.product-sync > p { flex-basis: 100%; }
</style>
