const CODE_CONTEXT_RE =
  /验证码|校验码|动态码|安全码|一次性密码|verification\s*code|security\s*code|login\s*code|sign[- ]?in\s*code|one[- ]?time|passcode|\botp\b|\b2fa\b|temporary\b.*\bcode/i

const LABELED_CODE_RE =
  /(?:验证码|校验码|动态码|安全码|verification\s*code|security\s*code|login\s*code|sign[- ]?in\s*code|one[- ]?time\s*(?:code|passcode|password)|passcode|\botp\b)\s*(?:is|为|是|:|：)?\s*([0-9]{4,8})\b/i

const STANDALONE_DIGIT_LINE_RE = /^\s*([0-9]{4,8})\s*$/m
const ANY_DIGIT_CODE_RE = /\b([0-9]{6}|[0-9]{4}|[0-9]{8})\b/g

function isLikelyYear(code: string): boolean {
  if (code.length !== 4) return false
  const n = Number(code)
  return n >= 1990 && n <= 2099
}

export function extractVerificationCode(subject: string, body: string): string | null {
  const combined = `${subject}\n${body}`
  if (!CODE_CONTEXT_RE.test(combined)) return null

  const labeled = combined.match(LABELED_CODE_RE)
  if (labeled?.[1]) return labeled[1]

  const standalone = body.match(STANDALONE_DIGIT_LINE_RE)
  if (standalone?.[1] && !isLikelyYear(standalone[1])) {
    return standalone[1]
  }

  for (const match of body.matchAll(ANY_DIGIT_CODE_RE)) {
    const candidate = match[1]
    if (!isLikelyYear(candidate)) {
      return candidate
    }
  }
  return null
}
