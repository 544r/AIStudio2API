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

const effortLabels: Record<string, string> = {
  xhigh: 'Extra High (xhigh / EXTRA_HIGH)',
  high: 'High (high)',
  medium: 'Medium (medium)',
  low: 'Low (low)',
  minimal: 'Minimal (minimal)',
}

// 强度顺序由弱到强，与后端 closestSupportedThinkingLevel 保持一致的等级换算（MINIMAL=4, LOW=1, MEDIUM=2, HIGH=3, EXTRA_HIGH=5）
const levelOrder = ['minimal', 'low', 'medium', 'high', 'xhigh']
const modelLevelMap: Record<string, string> = {
  MINIMAL: 'minimal',
  LOW: 'low',
  MEDIUM: 'medium',
  HIGH: 'high',
  EXTRA_HIGH: 'xhigh',
}

const modelById = computed(() => {
  const map = new Map<string, Model>()
  for (const m of props.models) map.set(m.id, m)
  return map
})

function supportedEfforts(target: string): string[] {
  const model = modelById.value.get(target)
  if (!model) return []
  return (model.thinking_levels ?? [])
    .map((lv) => modelLevelMap[lv] ?? '')
    .filter(Boolean)
}

// 与后端一致：不支持请求档位时，先向下找最近的更低档，再向上找最近的更高档
function closestSupportedEffort(requested: string, supported: string[]): string {
  if (!supported.length || supported.includes(requested)) return requested
  const rank = levelOrder.indexOf(requested)
  if (rank < 0) return ''
  for (let distance = 1; distance < levelOrder.length; distance++) {
    const lower = levelOrder[rank - distance]
    const upper = levelOrder[rank + distance]
    if (lower && supported.includes(lower)) return lower
    if (upper && supported.includes(upper)) return upper
  }
  return ''
}

function effortOptionsFor(target: string) {
  const model = modelById.value.get(target)
  const supported = supportedEfforts(target)
  const defaultEffort = model?.default_thinking_level
    ? modelLevelMap[model.default_thinking_level] ?? ''
    : ''
  const defaultText = defaultEffort ? effortLabels[defaultEffort] ?? defaultEffort : '模型自身默认'
  const options = [{ value: '', label: `不指定（用默认：${defaultText}）` }]
  for (const effort of levelOrder) {
    if (supported.includes(effort)) {
      options.push({ value: effort, label: effortLabels[effort] ?? effort })
    }
  }
  return options
}

function effortHint(target: string, effort: string): string {
  if (!target || !effort) return ''
  const model = modelById.value.get(target)
  if (!model) return ''
  const supported = supportedEfforts(target)
  if (supported.includes(effort)) return ''
  const fallback = closestSupportedEffort(effort, supported)
  if (fallback) {
    return `⚠ ${target} 不支持 ${effort}，运行时会自动降级为 ${fallback}。建议直接改为 ${fallback}。`
  }
  return `⚠ ${target} 不支持指定思考档位（thinking_levels 为空），配置 ${effort} 不会生效，建议改为「不指定」。`
}

function onTargetChange(row: { alias: string; target: string; effort: string }) {
  const target = row.target.trim() || row.alias.trim()
  const supported = supportedEfforts(target)
  if (row.effort && !supported.includes(row.effort)) {
    row.effort = closestSupportedEffort(row.effort, supported)
  }
}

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

function normalizeAllowlist(value: string): string {
  return value
    .split(',')
    .map((s) => s.trim().replace(/^models\//, ''))
    .filter(Boolean)
    .sort()
    .join(',')
}

function normalizeMappingString(value: string): string {
  return parseMapping(value)
    .map((r) => ({ alias: r.alias, target: r.target || r.alias, effort: r.effort }))
    .filter((r) => r.alias && r.target)
    .map((r) => (r.effort ? `${r.alias}:${r.target}(${r.effort})` : `${r.alias}:${r.target}`))
    .sort()
    .join(',')
}

function snapshotOf(allowlist: string, mapping: string): string {
  const list = normalizeAllowlist(allowlist)
  return JSON.stringify({ enabled: list.length > 0, allowlist: list, mapping: normalizeMappingString(mapping) })
}

const baseline = ref('')
const savedAt = ref('')

function syncFromConfig() {
  if (!props.config) return
  const list = normalizeAllowlist(props.config.model_allowlist)
  enabled.value = list.length > 0
  selected.value = new Set(list ? list.split(',') : [])
  rows.value = parseMapping(props.config.model_mapping)
  baseline.value = snapshotOf(props.config.model_allowlist, props.config.model_mapping)
}
watch(() => props.config?.model_allowlist, () => { if (!saving.value) syncFromConfig() })
watch(() => props.config?.model_mapping, () => { if (!saving.value) syncFromConfig() })
syncFromConfig()

const currentSnapshot = computed(() => {
  const allowlist = enabled.value ? [...selected.value].sort().join(',') : ''
  const entries: string[] = []
  for (const row of rows.value) {
    const alias = row.alias.trim()
    const target = row.target.trim() || alias
    if (!alias || !target) continue
    const effort = row.effort.trim()
    entries.push(effort ? `${alias}:${target}(${effort})` : `${alias}:${target}`)
  }
  return snapshotOf(allowlist, entries.join(','))
})

const dirty = computed(() => baseline.value !== currentSnapshot.value)

function discardChanges() {
  syncFromConfig()
  savedAt.value = ''
}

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
  if (!props.config || !dirty.value || saving.value) return
  saving.value = true
  try {
    const allowlist = enabled.value ? [...selected.value].sort().join(',') : ''
    const updated = await api.saveConfig({
      ...props.config,
      model_allowlist: allowlist,
      model_mapping: buildMappingString(),
    })
    baseline.value = snapshotOf(updated.model_allowlist, updated.model_mapping)
    savedAt.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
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
      <p class="mb-2 text-xs text-gray-500">
        思考档位下拉框只列出目标模型目录里真实支持的档位（标明了该模型的默认档），换目标模型时若原档位不支持会自动改为最接近的可用档位。
      </p>
      <div v-for="(row, index) in rows" :key="index" class="mb-2">
        <div class="flex flex-wrap items-center gap-2 text-xs">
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
            @change="onTargetChange(row)"
          >
            <option value="">同对外名称（默认同名模型）</option>
            <option v-for="id in modelIds" :key="id" :value="id">{{ id }}</option>
          </select>
          <select
            v-model="row.effort"
            class="rounded border px-2 py-1.5"
            :class="effortHint(row.target.trim() || row.alias.trim(), row.effort)
              ? 'border-amber-500/60 bg-amber-500/10 text-amber-200'
              : 'border-line bg-canvas text-gray-200'"
            aria-label="思考档位"
          >
            <option v-for="opt in effortOptionsFor(row.target.trim() || row.alias.trim())" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
            <option
              v-if="row.effort && !supportedEfforts(row.target.trim() || row.alias.trim()).includes(row.effort)"
              :value="row.effort"
            >
              {{ row.effort }}（该模型不支持）
            </option>
          </select>
          <button type="button" class="rounded px-2 py-1 text-red-300 hover:bg-red-500/10" @click="removeRow(index)">删除</button>
        </div>
        <div
          v-if="effortHint(row.target.trim() || row.alias.trim(), row.effort)"
          class="mt-1 flex flex-wrap items-center gap-2 text-xs text-amber-300"
        >
          <span>{{ effortHint(row.target.trim() || row.alias.trim(), row.effort) }}</span>
          <button
            v-if="closestSupportedEffort(row.effort, supportedEfforts(row.target.trim() || row.alias.trim()))"
            type="button"
            class="rounded border border-amber-500/40 px-2 py-0.5 text-amber-200 hover:bg-amber-500/20"
            @click="row.effort = closestSupportedEffort(row.effort, supportedEfforts(row.target.trim() || row.alias.trim()))"
          >
            改为 {{ closestSupportedEffort(row.effort, supportedEfforts(row.target.trim() || row.alias.trim())) }}
          </button>
        </div>
      </div>
    </div>

    <div class="mt-3 flex flex-wrap items-center justify-end gap-3 border-t border-line pt-3 text-xs">
      <span v-if="dirty" class="font-medium text-amber-300">● 有未保存的更改（尚未生效）</span>
      <span v-else-if="savedAt" class="font-medium text-emerald-400">✓ 已保存并生效（{{ savedAt }}）</span>
      <span v-else class="text-emerald-400/90">✓ 当前显示与服务器已生效配置一致</span>
      <button
        v-if="dirty"
        type="button"
        class="rounded border border-line px-3 py-1.5 text-gray-300 hover:bg-raised"
        :disabled="saving"
        @click="discardChanges"
      >
        放弃更改（还原为已保存配置）
      </button>
      <button
        type="button"
        class="rounded px-4 py-1.5 font-medium transition"
        :class="dirty
          ? 'bg-blue-600 text-white hover:bg-blue-500'
          : 'cursor-not-allowed border border-emerald-500/40 bg-emerald-500/10 text-emerald-300'"
        :disabled="saving || !dirty"
        @click="save"
      >
        {{ saving ? '保存中…' : dirty ? '保存并立即生效' : '已保存生效' }}
      </button>
    </div>
  </div>
</template>
