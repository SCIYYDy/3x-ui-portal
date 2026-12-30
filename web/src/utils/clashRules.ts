import type {
  ClashRuleTargetOption,
  ClashRuleValidationError,
  ClashRulesetConfig,
  ClashRulesetMode,
} from '../types'

export const QUICK_INSERT_RULE_TYPES = [
  'DOMAIN-SUFFIX',
  'DOMAIN',
  'DOMAIN-KEYWORD',
  'DOMAIN-REGEX',
  'IP-CIDR',
  'IP-CIDR6',
  'GEOIP',
  'GEOSITE',
  'DST-PORT',
  'PROCESS-NAME',
  'RULE-SET',
] as const

export type QuickInsertRuleType = (typeof QUICK_INSERT_RULE_TYPES)[number]

export const ALLOWED_MIHOMO_RULE_TYPES = new Set<string>([
  'DOMAIN',
  'DOMAIN-SUFFIX',
  'DOMAIN-KEYWORD',
  'DOMAIN-REGEX',
  'GEOSITE',
  'IP-CIDR',
  'IP-CIDR6',
  'SRC-IP-CIDR',
  'IP-ASN',
  'GEOIP',
  'DST-PORT',
  'SRC-PORT',
  'IN-PORT',
  'PROCESS-NAME',
  'PROCESS-PATH',
  'RULE-SET',
  'MATCH',
])

export const NO_RESOLVE_RULE_TYPES = new Set<string>([
  'IP-CIDR',
  'IP-CIDR6',
  'SRC-IP-CIDR',
  'IP-ASN',
  'GEOIP',
  'RULE-SET',
])

export const RULESET_NAME_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/
const GEO_IDENT_RE = /^[A-Za-z0-9_!-]+$/
const IPV4_PART_RE = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)$/

export interface RuleDuplicateInfo {
  line: number
  firstLine: number
  rule: string
}

export interface LiveClashRulesAnalysis {
  validCount: number
  errors: ClashRuleValidationError[]
  duplicates: RuleDuplicateInfo[]
  hasProxyTypo: boolean
  matchTruncationLine: number | null
}

/**
 * Derives live effective rule targets from the backend's valid_rule_targets list,
 * dynamically tracking edits to clash_auto_group_name before saving without hardcoding targets.
 */
export function computeEffectiveRuleTargets(
  serverTargets: ClashRuleTargetOption[],
  savedAutoGroupName: string,
  currentAutoGroupName: string,
): ClashRuleTargetOption[] {
  if (!serverTargets || serverTargets.length === 0) return []

  const selectGroup = serverTargets.find((t) => t.kind === 'proxy-group')?.value || ''
  const proxyGroups = serverTargets.filter((t) => t.kind === 'proxy-group')
  const fallbackGroup = proxyGroups.length >= 3 ? proxyGroups[proxyGroups.length - 1].value : ''

  const savedAuto = (savedAutoGroupName || '').trim() || 'auto'
  let nextAuto = (currentAutoGroupName || '').trim()
  if (
    !nextAuto ||
    nextAuto === selectGroup ||
    nextAuto === fallbackGroup ||
    nextAuto.toUpperCase() === 'DIRECT' ||
    nextAuto.toUpperCase() === 'REJECT'
  ) {
    nextAuto = 'auto'
  }

  let replacedAuto = false
  return serverTargets.map((item) => {
    if (!replacedAuto && item.kind === 'proxy-group' && item.value === savedAuto) {
      replacedAuto = true
      return {
        ...item,
        value: nextAuto,
        label: `${nextAuto}（自动测速组）`,
      }
    }
    return { ...item }
  })
}

export function findSelectGroupName(targets: ClashRuleTargetOption[]): string {
  const firstGroup = targets.find((t) => t.kind === 'proxy-group')
  return firstGroup?.value || '🚀 节点选择'
}

export function findFallbackGroupName(targets: ClashRuleTargetOption[]): string {
  const groups = targets.filter((t) => t.kind === 'proxy-group')
  if (groups.length > 0) {
    return groups[groups.length - 1].value
  }
  return '🐟 漏网之鱼'
}

export function ruleValuePlaceholder(ruleType: string): string {
  switch (ruleType) {
    case 'DOMAIN-SUFFIX':
      return '例如 corp.example.com'
    case 'DOMAIN':
      return '例如 api.example.com'
    case 'DOMAIN-KEYWORD':
      return '例如 internal'
    case 'DOMAIN-REGEX':
      return '例如 ^api-\\d+\\.example\\.com$'
    case 'IP-CIDR':
      return '例如 198.51.100.0/24'
    case 'IP-CIDR6':
      return '例如 2001:db8::/32'
    case 'GEOIP':
      return '例如 CN 或 LAN'
    case 'GEOSITE':
      return '例如 cn 或 google'
    case 'DST-PORT':
      return '例如 443 或 80/443/8000-8080'
    case 'PROCESS-NAME':
      return '例如 curl 或 git'
    case 'RULE-SET':
      return '选择或输入已启用的托管规则集名'
    default:
      return '输入匹配值'
  }
}

function cleanLinePrefixAndQuotes(raw: string): string {
  let line = raw.trim()
  if (line.startsWith('- ') || line.startsWith('-\t')) {
    line = line.slice(1).trim()
  }
  if (
    line.length >= 2 &&
    ((line.startsWith("'") && line.endsWith("'")) || (line.startsWith('"') && line.endsWith('"')))
  ) {
    line = line.slice(1, -1).trim()
  }
  return line
}

function hasControlChar(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i)
    if (c < 0x20 || c === 0x7f) return true
  }
  return false
}

function validateDomainValue(ruleType: string, val: string): string {
  if (/\s/.test(val)) return `${ruleType} 不能包含空白字符`
  const lower = val.toLowerCase()
  if (lower.includes('://') || lower.startsWith('http:') || lower.startsWith('https:')) {
    return `${ruleType} 不能包含协议前缀（如 http:// 或 https://）`
  }
  if (val.includes('/')) return `${ruleType} 不能包含路径斜杠 /`
  if (val.includes(':')) return `${ruleType} 不能包含端口号或冒号 :`

  let host = val
  if (host.startsWith('+.') || host.startsWith('*.')) {
    host = host.slice(2)
  } else if (host.startsWith('.')) {
    host = host.slice(1)
  }
  if (!host || host.length > 253) return `${ruleType} 域名格式无效`

  const labels = host.split('.')
  for (const label of labels) {
    if (!label || label.length > 63) return `${ruleType} 域名标签长度无效（${val}）`
    if (label.startsWith('-') || label.endsWith('-')) return `${ruleType} 域名标签不能以 - 开头或结尾（${val}）`
    if (!/^[A-Za-z0-9_*?-]+$/.test(label) || label.includes('?')) {
      return `${ruleType} 域名包含非法字符（${val}）`
    }
  }
  return ''
}

function isValidIPv4CIDR(val: string): boolean {
  const parts = val.split('/')
  if (parts.length !== 2) return false
  const [ip, prefixStr] = parts
  if (!/^\d+$/.test(prefixStr)) return false
  const prefix = Number(prefixStr)
  if (!Number.isInteger(prefix) || prefix < 0 || prefix > 32) return false
  const octets = ip.split('.')
  if (octets.length !== 4) return false
  return octets.every((o) => IPV4_PART_RE.test(o))
}

function isValidIPv6CIDR(val: string): boolean {
  const parts = val.split('/')
  if (parts.length !== 2) return false
  const [ip, prefixStr] = parts
  if (!/^\d+$/.test(prefixStr)) return false
  const prefix = Number(prefixStr)
  if (!Number.isInteger(prefix) || prefix < 0 || prefix > 128) return false
  if (!ip.includes(':')) return false
  // Validate standard IPv6 address syntax (including :: shorthand and optional IPv4 tail)
  if (ip.split('::').length > 2) return false
  const [left, right] = ip.split('::')
  const leftParts = left ? left.split(':') : []
  const rightParts = right ? right.split(':') : []
  const allParts = [...leftParts, ...rightParts]
  if (ip.includes('::')) {
    if (allParts.length > 7) return false
  } else if (allParts.length !== 8) {
    return false
  }
  return allParts.every((seg) => /^[0-9a-fA-F]{1,4}$/.test(seg))
}

function validatePortSpec(val: string): string {
  const segments = val.split('/')
  for (const rawSeg of segments) {
    const seg = rawSeg.trim()
    if (!seg) return '端口表达式包含空段'
    if (seg.includes('-')) {
      const bounds = seg.split('-')
      if (bounds.length !== 2 || !/^\d+$/.test(bounds[0]) || !/^\d+$/.test(bounds[1])) {
        return `端口区间 "${seg}" 格式无效`
      }
      const a = Number(bounds[0])
      const b = Number(bounds[1])
      if (a < 1 || b > 65535 || a > b) {
        return `端口区间 "${seg}" 必须在 1–65535 且起始端口不大于结束端口`
      }
    } else {
      if (!/^\d+$/.test(seg)) return `端口 "${seg}" 必须为 1–65535 整数`
      const p = Number(seg)
      if (p < 1 || p > 65535) return `端口 "${seg}" 必须在 1–65535 之间`
    }
  }
  return ''
}

export function analyzeClashRules(
  template: string,
  validTargets: ClashRuleTargetOption[],
  rulesets: ClashRulesetConfig[],
  mode: ClashRulesetMode,
): LiveClashRulesAnalysis {
  const targetSet = new Set(validTargets.map((t) => t.value))
  const selectGroup = findSelectGroupName(validTargets)
  const rulesetMap = new Map<string, ClashRulesetConfig>()
  for (const rs of rulesets) {
    const name = rs.name.trim().toLowerCase()
    if (name && !rulesetMap.has(name)) {
      rulesetMap.set(name, rs)
    }
  }
  const hasEnabledRulesets = mode === 'managed' && rulesets.some((r) => r.enabled)

  const seenCond = new Map<
    string,
    { firstLine: number; target: string; noResolve: boolean; fullKey: string }
  >()

  const errors: ClashRuleValidationError[] = []
  const duplicates: RuleDuplicateInfo[] = []
  let validCount = 0
  let hasProxyTypo = false
  let firstMatchLine: number | null = null
  let matchTruncationLine: number | null = null

  const rawLines = (template || '').split('\n')

  for (let i = 0; i < rawLines.length; i++) {
    const lineNo = i + 1
    const trimmed = rawLines[i].replace(/\r$/, '').trim()
    if (!trimmed || trimmed.startsWith('#')) continue

    const cleaned = cleanLinePrefixAndQuotes(trimmed)
    if (!cleaned) continue

    if (firstMatchLine !== null && matchTruncationLine === null) {
      matchTruncationLine = firstMatchLine
    }

    const parts = cleaned.split(',').map((p) => p.trim())
    const ruleType = (parts[0] || '').toUpperCase()

    if (!ALLOWED_MIHOMO_RULE_TYPES.has(ruleType)) {
      errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：不支持的规则类型 "${parts[0]}"` })
      continue
    }

    if (ruleType === 'MATCH') {
      if (parts.length !== 2 || !parts[1]) {
        errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：MATCH 规则必须为 2 段格式（MATCH,目标策略组）` })
        continue
      }
      const target = parts[1]
      if (targetSet.size > 0 && !targetSet.has(target)) {
        if (target.toUpperCase() === 'PROXY') {
          hasProxyTypo = true
          errors.push({
            line: lineNo,
            raw: trimmed,
            message: `第 ${lineNo} 行：目标策略组 "PROXY" 不存在，请改为 "${selectGroup}"`,
          })
        } else {
          errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：未知目标策略组 "${target}"` })
        }
        continue
      }
      if (firstMatchLine === null) {
        firstMatchLine = lineNo
      }
      const condKey = 'MATCH'
      const fullKey = `MATCH,${target}`
      const prev = seenCond.get(condKey)
      if (prev) {
        if (prev.fullKey === fullKey) {
          duplicates.push({ line: lineNo, firstLine: prev.firstLine, rule: fullKey })
        } else {
          errors.push({
            line: lineNo,
            raw: trimmed,
            message: `第 ${lineNo} 行与第 ${prev.firstLine} 行匹配条件冲突（MATCH 目标分别为 "${prev.target}" 与 "${target}"），请保留其一`,
          })
        }
        continue
      }
      seenCond.set(condKey, { firstLine: lineNo, target, noResolve: false, fullKey })
      validCount++
      continue
    }

    if (parts.length < 3 || parts.length > 4) {
      errors.push({
        line: lineNo,
        raw: trimmed,
        message: `第 ${lineNo} 行：规则分段数无效（应为 3 段 TYPE,VALUE,TARGET 或 4 段含 no-resolve，当前 ${parts.length} 段）`,
      })
      continue
    }

    const val = parts[1]
    const target = parts[2]
    let hasNoResolve = false

    if (parts.length === 4) {
      if (parts[3].toLowerCase() !== 'no-resolve') {
        errors.push({
          line: lineNo,
          raw: trimmed,
          message: `第 ${lineNo} 行：第 4 段仅允许为 no-resolve，不能为 "${parts[3]}"`,
        })
        continue
      }
      if (!NO_RESOLVE_RULE_TYPES.has(ruleType)) {
        errors.push({
          line: lineNo,
          raw: trimmed,
          message: `第 ${lineNo} 行：规则类型 ${ruleType} 不支持 no-resolve 参数`,
        })
        continue
      }
      hasNoResolve = true
    }

    if (!val) {
      errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：${ruleType} 匹配值不能为空` })
      continue
    }
    if (hasControlChar(val)) {
      errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：${ruleType} 匹配值包含非法控制字符` })
      continue
    }

    let valErr = ''
    let normValKey = val

    switch (ruleType) {
      case 'DOMAIN':
      case 'DOMAIN-SUFFIX':
        valErr = validateDomainValue(ruleType, val)
        normValKey = val.toLowerCase()
        break
      case 'DOMAIN-KEYWORD':
        if (/\s/.test(val)) valErr = 'DOMAIN-KEYWORD 匹配值不能包含空白字符'
        normValKey = val.toLowerCase()
        break
      case 'DOMAIN-REGEX':
        try {
          new RegExp(val)
        } catch {
          valErr = 'DOMAIN-REGEX 正则语法错误'
        }
        break
      case 'IP-CIDR':
      case 'SRC-IP-CIDR':
        if (!isValidIPv4CIDR(val)) valErr = `${ruleType} 必须为合法 IPv4 CIDR（例如 198.51.100.0/24）`
        normValKey = val.toLowerCase()
        break
      case 'IP-CIDR6':
        if (!isValidIPv6CIDR(val)) valErr = 'IP-CIDR6 必须为合法 IPv6 CIDR（例如 2001:db8::/32）'
        normValKey = val.toLowerCase()
        break
      case 'IP-ASN':
        if (!/^[1-9]\d*$/.test(val)) valErr = 'IP-ASN 必须为正整数'
        break
      case 'GEOIP':
      case 'GEOSITE':
        if (!GEO_IDENT_RE.test(val)) valErr = `${ruleType} 标识 "${val}" 无效`
        normValKey = val.toLowerCase()
        break
      case 'DST-PORT':
      case 'SRC-PORT':
      case 'IN-PORT':
        valErr = validatePortSpec(val)
        break
      case 'PROCESS-NAME':
      case 'PROCESS-PATH':
        break
      case 'RULE-SET': {
        const lower = val.toLowerCase()
        normValKey = lower
        if (mode !== 'managed') {
          valErr = `纯手动模式下无法引用 RULE-SET "${val}"，请切换为托管模式`
        } else {
          const rs = rulesetMap.get(lower)
          if (!rs) {
            valErr = `RULE-SET 引用的规则集 "${val}" 不存在于当前托管规则集列表中`
          } else if (!rs.enabled) {
            valErr = `RULE-SET 引用的规则集 "${lower}" 当前未启用`
          }
        }
        break
      }
    }

    if (valErr) {
      errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：${valErr}` })
      continue
    }

    if (targetSet.size > 0 && !targetSet.has(target)) {
      if (target.toUpperCase() === 'PROXY') {
        hasProxyTypo = true
        errors.push({
          line: lineNo,
          raw: trimmed,
          message: `第 ${lineNo} 行：目标策略组 "PROXY" 不存在，请改为 "${selectGroup}"`,
        })
      } else {
        errors.push({ line: lineNo, raw: trimmed, message: `第 ${lineNo} 行：未知目标策略组 "${target}"` })
      }
      continue
    }

    const condKey = `${ruleType},${normValKey}`
    const canonicalRule = `${ruleType},${val},${target}${hasNoResolve ? ',no-resolve' : ''}`
    const fullKey = `${condKey},${target}${hasNoResolve ? ',no-resolve' : ''}`
    const prev = seenCond.get(condKey)

    if (prev) {
      if (prev.fullKey === fullKey) {
        duplicates.push({ line: lineNo, firstLine: prev.firstLine, rule: canonicalRule })
      } else if (prev.target !== target) {
        errors.push({
          line: lineNo,
          raw: trimmed,
          message: `第 ${lineNo} 行与第 ${prev.firstLine} 行匹配条件冲突（目标分别为 "${prev.target}" 与 "${target}"），请保留其一`,
        })
      } else {
        errors.push({
          line: lineNo,
          raw: trimmed,
          message: `第 ${lineNo} 行与第 ${prev.firstLine} 行匹配条件重复但 no-resolve 选项不一致，请保留其一`,
        })
      }
      continue
    }

    seenCond.set(condKey, { firstLine: lineNo, target, noResolve: hasNoResolve, fullKey })
    validCount++
  }

  if (firstMatchLine !== null && hasEnabledRulesets && matchTruncationLine === null) {
    matchTruncationLine = firstMatchLine
  }

  return {
    validCount,
    errors,
    duplicates,
    hasProxyTypo,
    matchTruncationLine,
  }
}

export function replaceProxyTarget(template: string, selectGroupName: string): string {
  return template
    .split('\n')
    .map((line) => {
      const trimmed = line.replace(/\r$/, '').trim()
      if (!trimmed || trimmed.startsWith('#')) return line
      const cleaned = cleanLinePrefixAndQuotes(trimmed)
      const parts = cleaned.split(',').map((p) => p.trim())
      if (parts.length === 2 && parts[0].toUpperCase() === 'MATCH' && parts[1].toUpperCase() === 'PROXY') {
        return `MATCH,${selectGroupName}`
      }
      if ((parts.length === 3 || parts.length === 4) && parts[2].toUpperCase() === 'PROXY') {
        parts[2] = selectGroupName
        return parts.join(',')
      }
      return line
    })
    .join('\n')
}
