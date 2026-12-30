<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '@/api'
import type { Model, ServiceConfig } from '@/types'

const props = defineProps<{
  models: Model[]
  config: ServiceConfig | null
}>()
const emit = defineEmits<{
  saved: [config: ServiceConfig]
  notice: [message: string, type: 'success' | 'error']
}>()

const enabled = ref(false)
const selected = ref<Set<string>>(new Set())
const rows = ref<{ alias: string; target: string; effort: string }[]>([])
const saving = ref(false)

const efforts = [
  { value: '', label: '不指定（用模型默认）' },
  { value: 'xhigh', label: 'Extra High (xhigh)' },
  { value: 'high', label: 'High (high)' },
  { value: 'medium', label: 'Medium (medium)' },
  { value: 'low', label: 'Low (low)' },
  { value: 'minimal', label: 'Minimal (minimal)' },
  { value: 'none', label: '关闭思考 (none)' },
]

function parseMapping(value: string): { alias: string; target: string; effort: string }[] {
  const out: { alias: string; target: string; effort: string }[] = []
  for (const item of value.split(',')) {
    const text = item.trim()
    if (!text) continue
    const idx = text.lastIndexOf(':')
    if (idx <= 0) continue
    const alias = text.slice(0, idx).trim().replace(/^models\//, '')
    let target = text.slice(idx + 1).trim().replace(/^models\//, '')
    let effort = ''
    const open = target.lastIndexOf('(')
    if (open > 0 && target.endsWith(')')) {
      effort = target.slice(open + 1, -1).toLowerCase()
      target = target.slice(0, open).trim()
    }
    out.push({ alias, target, effort })
  }
  return out
}

function syncFromConfig() {
  if (!props.config) return
  const list = props.config.model_allowlist.split(',').map((s) => s.trim().replace(/^models\//, '')).filter(Boolean)
  enabled.value = list.length > 0
  selected.value = new Set(list)
  rows.value = parseMapping(props.config.model_mapping)
}
watch(() => props.config, syncFromConfig, { immediate: true })

const modelIds = computed(() => {
  const set = new Set(props.models.map((m) => m.id))
  for (const id of selected.value) set.add(id)
  return [...set]
})

function toggleModel(id: string) {
  const next = new Set(selected.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selected.value = next
}

function addRow() {
  rows.value.push({ alias: '', target: '', effort: 'xhigh' })
}

function removeRow(index: number) {
  rows.value = rows.value.filter((_, i) => i !== index)
}

function toggleAllowAll() {
  enabled.value = !enabled.value
  if (enabled.value && selected.value.size === 0) {
    // 首次开启默认先勾选常用对话模型，而不是勾满一堆图像/TTS/Agent
    const defaults = modelIds.value.filter((id) => /gemini-4|gemini-3/.test(id) && !/tts|image|live|transcribe/.test(id))
    selected.value = new Set(defaults.slice(0, 20))
  }
}

function buildMappingString(): string {
  const entries: string[] = []
  for (const row of rows.value) {
    const alias = row.alias.trim()
    const target = row.target.trim() || alias
    if (!alias || !target) continue
    const effort = row.effort.trim()
    const mapped = effort && effort !== 'auto' ? `${target}(${effort})` : target
    entries.push(`${alias}:${mapped}`)
  }
  return entries.join(', ')
}

async function save() {
  if (!props.config) return
  saving.value = true
  try {
    const allowlist = enabled.value ? [...selected.value].join(',') : ''
    const updated = await api.saveConfig({
      ...props.config,
      model_allowlist: allowlist,
      model_mapping: buildMappingString(),
    })
    emit('saved', updated)
    emit('notice', '客户端模型白名单与思考档映射已保存并立即生效（无需重启服务）', 'success')
  } catch (reason) {
    emit('notice', reason instanceof Error ? reason.message : String(reason), 'error')
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div v-if="config" class="mb-4 rounded-lg border border-line bg-panel p-4">
    <div class="flex flex-wrap items-start gap-3">
      <div class="min-w-0 flex-1">
        <h3 class="text-sm font-semibold text-white">客户端可见模型与隐藏思考档</h3>
        <p class="mt-1 text-xs leading-5 text-gray-400">
          开启白名单后，客户端从 <code>/v1/models</code> / <code>/v1beta/models</code> 只会看到你勾选的模型；列表外模型直接调用也会返回 404。下方映射给对外模型绑定思考档（如 gemini-4-neon 固定走 xhigh），客户端看到与请求的仍然只是干净的模型名，不会带 (xhigh) 后缀；后台配了思考档时强制优先于客户端自传的思考参数。
        </p>
      </div>
      <label class="flex cursor-pointer items-center gap-2 rounded border border-line bg-canvas px-3 py-1.5 text-xs text-gray-200">
        <input type="checkbox" :checked="enabled" @change="toggleAllowAll" />
        <span>启用对外模型白名单</span>
      </label>
    </div>

    <div v-if="enabled" class="mt-3">
      <div class="mb-2 flex flex-wrap items-center justify-between gap-2 text-xs text-gray-400">
        <span>已勾选 {{ selected.size }} 个对外模型（客户端可见）</span>
        <div class="flex gap-2">
          <button type="button" class="text-blue-300 hover:underline" @click="selected = new Set(modelIds)">全选</button>
          <button type="button" class="text-blue-300 hover:underline" @click="selected = new Set()">清空</button>
        </div>
      </div>
      <div class="grid max-h-48 grid-cols-1 gap-1 overflow-y-auto rounded border border-line bg-canvas p-2 sm:grid-cols-2 lg:grid-cols-3">
        <label v-for="id in modelIds" :key="id" class="flex items-center gap-2 rounded px-2 py-1 text-xs text-gray-200 hover:bg-raised">
          <input type="checkbox" :checked="selected.has(id)" @change="toggleModel(id)" />
          <span class="truncate font-mono">{{ id }}</span>
        </label>
      </div>
    </div>

    <div class="mt-4 border-t border-line pt-3">
      <div class="mb-2 flex items-center justify-between">
        <span class="text-xs font-medium text-gray-300">别名与隐藏思考档映射</span>
        <button type="button" class="rounded border border-line px-2.5 py-1 text-xs text-blue-300 hover:bg-raised" @click="addRow">+ 添加一条映射</button>
      </div>
      <p v-if="rows.length === 0" class="text-xs text-gray-500">暂无映射。例如添加：对外名称 gemini-4-neon，目标模型 gemini-4-neon，思考档位 Extra High，客户端就只会看到干净的 gemini-4-neon。</p>
      <div v-for="(row, index) in rows" :key="index" class="mb-2 flex flex-wrap items-center gap-2 text-xs">
        <input
          v-model="row.alias"
          type="text"
          placeholder="对外模型名，如 gemini-4-neon"
          class="min-w-0 flex-1 basis-48 rounded border border-line bg-canvas px-2.5 py-1.5 font-mono text-gray-200"
        />
        <select
          v-model="row.target"
          class="min-w-0 flex-1 basis-48 rounded border border-line bg-canvas px-2 py-1.5 font-mono text-gray-200"
          aria-label="目标模型"
        >
          <option value="">同对外名称（默认同名模型）</option>
          <option v-for="id in modelIds" :key="id" :value="id">{{ id }}</option>
        </select>
        <select
          v-model="row.effort"
          class="rounded border border-line bg-canvas px-2 py-1.5 text-gray-200"
          aria-label="思考档位"
        >
          <option v-for="effort in efforts" :key="effort.value" :value="effort.value">{{ effort.label }}</option>
        </select>
        <button type="button" class="rounded px-2 py-1 text-red-300 hover:bg-red-500/10" @click="removeRow(index)">删除</button>
      </div>
    </div>

    <div class="mt-3 flex justify-end">
      <button
        type="button"
        class="rounded bg-blue-600 px-4 py-1.5 text-xs font-medium text-white hover:bg-blue-500 disabled:opacity-50"
        :disabled="saving"
        @click="save"
      >
        {{ saving ? '保存中…' : '保存并立即生效' }}
      </button>
    </div>
  </div>
</template>
