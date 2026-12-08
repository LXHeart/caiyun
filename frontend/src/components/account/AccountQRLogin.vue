<template>
  <div class="qr-login">
    <p class="qr-help">
      填写要绑定的手机号，用移动云盘 APP 扫码并确认，无需短信验证码。
    </p>
    <el-form
      label-width="80px"
      @submit.prevent="generate"
    >
      <el-form-item label="手机号">
        <el-input
          v-model="phone"
          placeholder="请输入扫码账号的手机号"
          maxlength="11"
          inputmode="tel"
          :disabled="busy || active"
        />
      </el-form-item>
      <el-form-item label="备注">
        <el-input
          v-model="remark"
          placeholder="可选备注"
          maxlength="200"
          :disabled="busy || active"
        />
      </el-form-item>
      <el-form-item label="重新登录">
        <el-checkbox
          v-model="force"
          :disabled="busy || active"
        >
          强制替换已有凭据
        </el-checkbox>
      </el-form-item>
      <p
        v-if="force"
        class="qr-help"
      >
        重新登录可能使当前云盘凭据失效，请仅在确实需要替换时使用。
      </p>
      <div
        class="qr-display"
        aria-live="polite"
      >
        <img
          v-if="image && active"
          :src="image"
          width="280"
          height="280"
          alt="移动云盘 APP 登录二维码"
          referrerpolicy="no-referrer"
        >
        <p
          v-if="message"
          role="status"
        >
          {{ message }}
        </p>
        <p
          v-if="active"
          class="qr-help"
        >
          剩余 {{ remaining }} 秒。请勿分享二维码，只扫描自己生成的二维码。
        </p>
      </div>
      <div class="qr-actions">
        <el-button
          v-if="!active"
          type="primary"
          :loading="busy"
          :disabled="!enabled || busy"
          native-type="submit"
        >
          {{ session ? '重新生成二维码' : '生成二维码' }}
        </el-button>
        <el-button
          v-else
          :loading="busy"
          @click="cancel"
        >
          取消扫码
        </el-button>
      </div>
      <p
        v-if="!enabled"
        class="qr-help"
      >
        扫码登录暂不可用，请稍后重试。
      </p>
    </el-form>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { createQRLogin, pollQRLogin, cancelQRLogin, type QRLoginStatus } from '@/api/account-qr'

const props = defineProps<{ enabled: boolean }>()
const emit = defineEmits<{ completed: [] }>()
const phone = ref('')
const remark = ref('')
const force = ref(false)
const busy = ref(false)
const session = ref<QRLoginStatus | null>(null)
const image = ref('')
const message = ref('')
const now = ref(Date.now())
const active = computed(() => ['waiting', 'scanned'].includes(session.value?.status || ''))
const remaining = computed(() => Math.max(0, Math.ceil((Date.parse(session.value?.expires_at || '') - now.value) / 1000)) || 0)
let generation = 0
let disposed = false
let timer: ReturnType<typeof setTimeout> | null = null
const clock = setInterval(() => {
  now.value = Date.now()
  if (active.value && remaining.value <= 0) {
    const id = session.value!.session_id
    stop()
    session.value!.status = 'expired'
    image.value = ''
    message.value = '二维码已过期，请重新生成'
    void cancelQRLogin(id).catch(() => {})
  }
}, 1000)

function stop() {
  generation += 1
  if (timer) clearTimeout(timer)
  timer = null
  busy.value = false
}

function schedule(id: string, current: number, seconds: number) {
  if (disposed || current !== generation || !active.value) return
  timer = setTimeout(() => { void poll(id, current) }, Math.max(3, Math.min(10, seconds || 3)) * 1000)
}

async function poll(id: string, current: number) {
  try {
    const result = (await pollQRLogin(id)).data
    if (disposed || current !== generation) return
    if (!result || result.session_id !== id) throw new Error('扫码状态响应异常')
    session.value = result
    message.value = result.message
    if (result.status === 'completed') {
      image.value = ''
      stop()
      emit('completed')
    } else if (active.value) {
      schedule(id, current, result.poll_after)
    } else {
      image.value = ''
    }
  } catch (error: any) {
    if (disposed || current !== generation) return
    if (error.response?.status === 429) { schedule(id, current, 3); return }
    stop()
    if (session.value) session.value.status = 'failed'
    image.value = ''
    message.value = '扫码状态查询中断，请先检查账号列表，再重新生成二维码'
    void cancelQRLogin(id).catch(() => {})
  }
}

async function generate() {
  if (!props.enabled || disposed || busy.value || active.value) return
  if (!/^1[3-9][0-9]{9}$/.test(phone.value.trim())) {
    message.value = '请输入正确的 11 位手机号'
    return
  }
  stop()
  const current = generation
  busy.value = true
  message.value = ''
  image.value = ''
  try {
    const result = (await createQRLogin({ phone: phone.value.trim(), force: force.value, remark: remark.value.trim() })).data
    if (disposed || current !== generation) {
      if (result?.session_id) void cancelQRLogin(result.session_id).catch(() => {})
      return
    }
    if (!result || !/^[a-f0-9]{32}$/.test(result.session_id) || !result.image?.startsWith('data:image/png;base64,') || result.status !== 'waiting' || !Number.isFinite(Date.parse(result.expires_at))) {
      if (result?.session_id) void cancelQRLogin(result.session_id).catch(() => {})
      throw new Error('二维码响应异常')
    }
    session.value = result
    image.value = result.image
    message.value = result.message
    now.value = Date.now()
    schedule(result.session_id, current, result.poll_after)
  } catch (error: any) {
    if (current === generation && !disposed) message.value = error.response?.data?.message || '二维码生成失败，请重试'
  } finally {
    if (current === generation && !disposed) busy.value = false
  }
}

async function cancel() {
  if (!session.value || busy.value) return
  const id = session.value.session_id
  stop()
  const current = generation
  busy.value = true
  image.value = ''
  try {
    const result = (await cancelQRLogin(id)).data
    if (disposed || current !== generation) return
    if (!result || result.session_id !== id || !['completed', 'cancelled', 'expired', 'failed'].includes(result.status)) throw new Error('取消结果未知')
    session.value = result
    message.value = result.message
    if (result.status === 'completed') emit('completed')
  } catch {
    if (disposed || current !== generation) return
    session.value!.status = 'failed'
    message.value = '取消结果未确认，请勿继续扫码；先检查账号列表，旧二维码五分钟后失效'
  } finally {
    if (current === generation && !disposed) busy.value = false
  }
}

onUnmounted(() => {
  disposed = true
  const id = active.value ? session.value?.session_id : undefined
  stop()
  clearInterval(clock)
  if (id) void cancelQRLogin(id).catch(() => {})
})
</script>

<style scoped>
.qr-help { color: var(--el-text-color-secondary); font-size: 13px; line-height: 1.7; margin: 8px 0 16px; }
.qr-display, .qr-actions { text-align: center; }
.qr-display img { display: block; max-width: 100%; height: auto; margin: 0 auto; background: white; }
.qr-display [role="status"] { line-height: 1.7; overflow-wrap: anywhere; }
</style>
