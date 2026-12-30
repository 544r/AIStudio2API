<script setup lang="ts">
import { computed, onActivated, onDeactivated, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '@/api'
import { useConsole } from '@/console'
import type { QuotaModelUsage, QuotaUsageReport } from '@/types'

// 用美国太平洋时区的日历零点确定额度日边界：夏令时 PDT = 北京时间 15:00，冬令时 PST = 北京时间 16:00
const PT_ZONE = 'America/Los_Angeles'

function ptParts(date: Date): { y: number; m: number; d: number } {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: PT_ZONE,
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
  }).formatToParts(date)
  const get = (type: string) => Number(parts.find((p) => p.type === type)?.value ?? 0)
  return { y: get('year'), m: get('month'), d: get('day') }
}

function ptOffsetMs(at: Date): number {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: PT_ZONE,
    hourCycle: 'h23',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).formatToParts(at)
  const get = (type: string) => Number(parts.find((p) => p.type === type)?.value ?? 0)
  const asUTC = Date.UTC(get('year'), get('month') - 1, get('day'), get('hour'), get('minute'), get('second'))
  return asUTC - Math.floor(at.getTime() / 1000) * 1000
}

function ptMidnightUTC(y: number, m: number, d: number): Date {
  let guess = Date.UTC(y, m - 1, d, 15 - 7, 0)
  for (let i = 0; i < 3; i++) {
    guess = Date.UTC(y, m - 1, d, 0, 0) - ptOffsetMs(new Date(guess))
  }
  return new Date(guess)
}

function shiftCalendarDay(y: number, m: number, d: number, delta: number): { y: number; m: number; d: number } {
  const dt = new Date(Date.UTC(y, m - 1, d + delta))
  return { y: dt.getUTCFullYear(), m: dt.getUTCMonth() + 1, d: dt.getUTCDate() }
}

function currentQuotaDay(now: Date): { from: Date; to: Date } {
  const { y, m, d } = ptParts(now)
  const start = ptMidnightUTC(y, m, d)
  if (now.getTime() < start.getTime()) {
    const prev = shiftCalendarDay(y, m, d, -1)
    return { from: ptMidnightUTC(prev.y, prev.m, prev.d), to: start }
  }
  const next = shiftCalendarDay(y, m, d, 1)
  return { from: start, to: ptMidnightUTC(next.y, next.m, next.d) }
}

const { cooldowns } = useConsole()

type Preset = 'quota-day' | '24h' | '6h'
const preset = ref<Preset>('quota-day')
const report = ref<QuotaUsageReport | null>(null)
const loading = ref(false)
const error = ref('')
const now = ref(Date.now())
const selectedAccount = ref('')
const selectedModel = ref('')
const selectedBucket = ref('')
const recordPage = ref(1)
let timer: number | undefined
let abort: AbortController | undefined

const beijingFmt = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
})
const fullFmt = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
})

const range = computed(() => {
  const current = new Date(now.value)
  if (preset.value === 'quota-day') return currentQuotaDay(current)
  if (preset.value === '6h') return { from: new Date(now.value - 6 * 3600_000), to: current }
  return { from: new Date(now.value - 24 * 3600_000), to: current }
})

const nextResetText = computed(() => {
  const ms = Math.max(0, range.value.to.getTime() - now.value)
  const h = Math.floor(ms / 3600000)
  const m = Math.floor((ms % 3600000) / 60000)
  return `${h}小时${m}分`
})

async function load() {
  abort?.abort()
  const current = new AbortController()
  abort = current
  loading.value = true
  error.value = ''
  let from = range.value.from
  let to = range.value.to
  if (selectedBucket.value) {
    from = new Date(selectedBucket.value)
    to = new Date(from.getTime() + (report.value?.bucket_seconds ?? 1800) * 1000)
  }
  const params = new URLSearchParams({
    from: from.toISOString(),
    to: to.toISOString(),
    page: String(recordPage.value),
    page_size: '200',
  })
  if (selectedAccount.value) params.set('account', selectedAccount.value)
  if (selectedModel.value) params.set('model', selectedModel.value)
  try {
    report.value = await api.quotaUsage(params, current.signal)
  } catch (reason) {
    if (!current.signal.aborted) error.value = reason instanceof Error ? reason.message : String(reason)
  } finally {
    if (abort === current) loading.value = false
  }
}

watch([preset, selectedAccount, selectedModel, selectedBucket, recordPage], () => void load())

onMounted(() => {
  void load()
  timer = window.setInterval(() => {
    now.value = Date.now()
  }, 15000)
})
onActivated(() => {
  now.value = Date.now()
  void load()
})
onDeactivated(() => abort?.abort())
onUnmounted(() => {
  if (timer !== undefined) window.clearInterval(timer)
})

function modelMap(row: QuotaUsageReport['accounts'][number]): Map<string, QuotaModelUsage> {
  return new Map(row.by_model.map((m) => [m.model, m]))
}

function openCell(account: string, model: string) {
  recordPage.value = 1
  selectedAccount.value = account
  selectedModel.value = model
}

function clearDrill() {
  recordPage.value = 1
  selectedAccount.value = ''
  selectedModel.value = ''
  selectedBucket.value = ''
}

const maxBucketAttempts = computed(() =>
  Math.max(1, ...(report.value?.buckets.map((b) => b.attempts) ?? [1])),
)

function coolingFor(account: string, model: string): string {
  const nowMs = now.value
  const hit = cooldowns.value.find(
    (c) =>
      (c.account_label === account || c.account_id === account) &&
      (c.model_id === model || c.scope.endsWith(':' + model) || c.scope === model) &&
      new Date(c.until).getTime() > nowMs,
  )
  if (!hit) return ''
  return `${beijingFmt.format(new Date(hit.until))} 恢复`
}

const records = computed(() => report.value?.records ?? [])
const modelsToShow = computed(() => {
  if (selectedModel.value) return [selectedModel.value]
  return report.value?.models ?? []
})
</script>
<template>
  <div class="rounded-lg border border-line bg-panel p-4">
    <div class="flex flex-wrap items-center gap-2">
      <div class="min-w-0 flex-1">
        <h3 class="text-base font-semibold text-white">账号 × 模型额度消耗</h3>
        <p class="mt-0.5 text-xs text-gray-400">
          按每个账号真实发出的请求次数统计（含失败、503、超时），Google 每日额度按美国太平洋零点重置（北京夏令时 15:00 / 冬令时 16:00）
        </p>
      </div>
      <div class="flex rounded border border-line text-xs">
        <button
          v-for="item in [
            { id: 'quota-day', label: '本额度日' },
            { id: '6h', label: '近 6 小时' },
            { id: '24h', label: '近 24 小时' },
          ]"
          :key="item.id"
          type="button"
          class="px-3 py-1.5"
          :class="preset === item.id ? 'bg-blue-600 text-white' : 'text-gray-300 hover:bg-raised'"
          @click="preset = item.id as Preset"
        >
          {{ item.label }}
        </button>
      </div>
      <button
        type="button"
        class="rounded border border-line px-2.5 py-1.5 text-xs text-gray-300 hover:bg-raised"
        @click="load"
      >
        刷新
      </button>
    </div>

    <div class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-gray-400">
      <span>当前时段（北京时间）：{{ fullFmt.format(range.from) }} – {{ fullFmt.format(range.to) }}</span>
      <span v-if="preset === 'quota-day'">距下次额度重置：{{ nextResetText }}</span>
      <span class="text-gray-500">30 分钟柱可点选时段 · 格子可点选下钻明细</span>
    </div>

    <p v-if="error" class="mt-3 rounded border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300">
      {{ error }}
    </p>

    <div
      v-if="report && report.buckets.length > 0"
      class="mt-3 flex h-16 items-end gap-[2px] overflow-x-auto rounded border border-line bg-canvas p-2"
      aria-label="时段消耗分布"
    >
      <button
        v-for="bucket in report.buckets"
        :key="bucket.at"
        type="button"
        v-tooltip="`${beijingFmt.format(new Date(bucket.at))}：共 ${bucket.attempts} 次（429: ${bucket.failed_429}，503: ${bucket.failed_503}）`"
        class="flex h-full min-w-[5px] flex-1 flex-col justify-end overflow-hidden rounded-t"
        :class="selectedBucket === bucket.at ? 'ring-1 ring-white' : ''"
        @click="selectedBucket = selectedBucket === bucket.at ? '' : bucket.at"
      >
        <span
          v-if="bucket.failed_429 + bucket.failed_503 > 0"
          class="w-full bg-red-500/70"
          :style="{ height: `${Math.max(8, ((bucket.failed_429 + bucket.failed_503) / maxBucketAttempts) * 100)}%` }"
        ></span>
        <span
          class="w-full bg-blue-500/70"
          :style="{ height: `${Math.max(4, ((bucket.attempts - bucket.failed_429 - bucket.failed_503) / maxBucketAttempts) * 100)}%` }"
        ></span>
      </button>
    </div>

    <div v-if="selectedAccount || selectedModel || selectedBucket" class="mt-2 flex flex-wrap items-center gap-2 text-xs">
      <span class="text-gray-400">当前筛选：</span>
      <span v-if="selectedAccount" class="rounded bg-blue-500/15 px-2 py-0.5 text-blue-200">{{ selectedAccount }}</span>
      <span v-if="selectedModel" class="rounded bg-blue-500/15 px-2 py-0.5 text-blue-200">{{ selectedModel }}</span>
      <span v-if="selectedBucket" class="rounded bg-blue-500/15 px-2 py-0.5 text-blue-200">{{ beijingFmt.format(new Date(selectedBucket)) }} 时段</span>
      <button type="button" class="text-blue-300 hover:underline" @click="clearDrill">清除筛选</button>
    </div>

    <div v-if="report" class="mt-3 overflow-x-auto">
      <p v-if="report.accounts.length === 0" class="py-6 text-center text-sm text-gray-500">该时段暂无尝试级消耗记录</p>
      <table v-else class="w-full border-collapse text-left text-xs">
        <thead>
          <tr class="border-b border-line text-gray-400">
            <th class="py-2 pr-3 font-medium">账号</th>
            <th v-for="model in modelsToShow" :key="model" class="px-2 py-2 font-medium">
              <span class="block max-w-[11rem] truncate" v-tooltip="model">{{ model }}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="row in report.accounts"
            v-show="!selectedAccount || row.account === selectedAccount"
            :key="row.account"
            class="border-b border-line/50 align-top"
          >
            <td class="py-2 pr-3 font-medium break-all text-gray-200">
              <button type="button" class="hover:text-blue-300" @click="selectedAccount = selectedAccount === row.account ? '' : row.account">{{ row.account }}</button>
              <div class="mt-1 text-[11px] font-normal text-gray-500">合计 {{ row.totals.attempts }} 次</div>
            </td>
            <td v-for="model in modelsToShow" :key="model" class="px-2 py-2">
              <template v-for="m in [modelMap(row).get(model)]" :key="model">
                <div
                  v-if="m"
                  role="button"
                  tabindex="0"
                  class="cursor-pointer rounded border px-2 py-1.5 transition hover:border-blue-400"
                  :class="selectedAccount === row.account && selectedModel === model ? 'border-blue-500 bg-blue-500/10' : 'border-line bg-canvas'"
                  @click="openCell(row.account, model)"
                  @keydown.enter="openCell(row.account, model)"
                >
                  <div class="font-mono text-sm font-semibold text-white">{{ m.attempts }}<span class="ml-1 text-[10px] font-normal text-gray-400">次</span></div>
                  <div class="mt-0.5 text-[11px] text-gray-400">
                    <span class="text-emerald-400">成 {{ m.succeeded }}</span> · <span :class="m.failed_429 > 0 ? 'text-amber-300' : ''">429:{{ m.failed_429 }}</span> · <span :class="m.failed_503 > 0 ? 'text-red-300' : ''">503:{{ m.failed_503 }}</span>
                  </div>
                  <div v-if="m.other_failed > 0" class="text-[11px] text-gray-500">其他错 {{ m.other_failed }}</div>
                  <div class="mt-0.5 text-[10px] text-gray-500">Token {{ (m.total_tokens / 1000).toFixed(1) }}k</div>
                </div>
                <div v-else class="px-1 text-gray-600">—</div>
                <div v-if="coolingFor(row.account, model)" class="mt-1 rounded bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-300">{{ coolingFor(row.account, model) }}</div>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="records.length > 0" class="mt-4 border-t border-line pt-3">
      <div class="mb-2 flex items-center justify-between text-xs text-gray-400">
        <span>尝试明细（北京时间，共 {{ report?.total_records ?? 0 }} 条，每页 200 条）</span>
        <div v-if="(report?.total_records ?? 0) > 200" class="flex items-center gap-2">
          <button type="button" class="rounded border border-line px-2 py-0.5 disabled:opacity-40" :disabled="recordPage <= 1" @click="recordPage--">上一页</button>
          <span>{{ recordPage }} / {{ Math.ceil((report?.total_records ?? 1) / 200) }}</span>
          <button type="button" class="rounded border border-line px-2 py-0.5 disabled:opacity-40" :disabled="recordPage * 200 >= (report?.total_records ?? 0)" @click="recordPage++">下一页</button>
        </div>
      </div>
      <div class="max-h-72 overflow-y-auto rounded border border-line">
        <table class="w-full text-left text-xs">
          <thead class="sticky top-0 bg-raised text-gray-400">
            <tr>
              <th class="px-2 py-1.5">时间</th>
              <th class="px-2 py-1.5">账号</th>
              <th class="px-2 py-1.5">模型</th>
              <th class="px-2 py-1.5">状态</th>
              <th class="px-2 py-1.5">结果</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(rec, index) in records" :key="rec.request_id + ':' + index" class="border-t border-line/40 text-gray-300">
              <td class="px-2 py-1 font-mono text-gray-400">{{ fullFmt.format(new Date(rec.time)) }}</td>
              <td class="px-2 py-1 break-all">{{ rec.account }}</td>
              <td class="px-2 py-1">{{ rec.model }}</td>
              <td class="px-2 py-1 font-mono">
                <span :class="rec.status === 429 ? 'text-amber-300' : rec.status >= 500 ? 'text-red-300' : rec.status < 300 ? 'text-emerald-300' : 'text-gray-300'">{{ rec.status }}</span>
              </td>
              <td class="max-w-xs truncate px-2 py-1 text-gray-400" v-tooltip="rec.error || rec.kind">{{ rec.kind === 'ok' ? '成功' : rec.error || rec.kind }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>
