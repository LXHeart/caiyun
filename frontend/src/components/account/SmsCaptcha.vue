<template>
  <div class="sms-captcha">
    <p>移动云盘安全验证：手动移动拼图到缺口，再确认发送。</p>
    <div
      class="puzzle-image"
      :style="{ aspectRatio: `${challenge.width} / ${challenge.height}` }"
    >
      <img
        :src="`data:image/png;base64,${challenge.picture}`"
        alt="官方拼图背景"
      >
      <img
        class="puzzle-piece"
        :src="`data:image/png;base64,${challenge.puzzle}`"
        alt="待移动的拼图"
        :style="{ width: `${challenge.puzzle_width / challenge.width * 100}%`, left: `${offset / challenge.width * 100}%` }"
      >
    </div>
    <input
      v-model.number="offset"
      type="range"
      aria-label="移动拼图"
      min="0"
      :max="challenge.width - challenge.puzzle_width"
      step="1"
      :disabled="busy"
      @input="moved = true"
    >
    <el-button
      :disabled="!moved || busy"
      :loading="busy"
      @click="$emit('confirm', offset)"
    >
      确认拼图并发送
    </el-button>
  </div>
</template>
<script setup lang="ts">
import { ref, watch } from 'vue'
import type { SmsCaptcha } from '@/api/account'
const props = defineProps<{ challenge: SmsCaptcha; busy: boolean }>()
defineEmits<{ confirm: [offset: number] }>()
const offset = ref(0)
const moved = ref(false)
watch(() => props.challenge, () => { offset.value = 0; moved.value = false })
</script>
<style scoped>
.sms-captcha { width: 100%; max-width: 360px; margin-bottom: 16px; }
.sms-captcha p { font-size: 13px; line-height: 1.6; }
.puzzle-image { position: relative; overflow: hidden; border: 1px solid var(--el-border-color); }
.puzzle-image > img { display: block; width: 100%; height: 100%; }
.puzzle-image > .puzzle-piece { position: absolute; top: 0; }
input[type='range'] { width: 100%; margin: 16px 0; cursor: pointer; }
</style>
