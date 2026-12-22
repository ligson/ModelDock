export function openRuntime() {
  window.dispatchEvent(new CustomEvent('modeldock-navigate', { detail: 'runtime' }))
}

// AtomicChat tested b13171. Earlier builds may have backports.
export function runtimeWarning(model: string, version?: string) {
  if (!/\bqwen[-_ ]?4(?!\d)/i.test(model)) return ''
  const build = Number(version?.match(/^b(\d+)$/)?.[1])
  if (!build) return '无法确认 llama.cpp 构建号，下载前请检查 Qwen4 分词器支持。'
  return build < 13171 ? `当前 llama.cpp b${build} 可能不支持 Qwen4 分词器，建议先更新到 b13171 或更高版本。` : ''
}
