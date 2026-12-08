// The session key tester. ssessionkeytester.zeabur.app logs in with the app's
// secret setting, tests Claude Session Keys and answers with what each
// account looks like. 检测 Claude 账号 and 导入账号 both go through here, so
// both write the same fields into a record.
//
// The tester's password is an app setting: the script never sees it, the Hub
// puts it into the request body where the script writes {{secret:...}}.

export const TESTER = "https://ssessionkeytester.zeabur.app";

// The tester answers with one JSON object per line (NDJSON).
type Line = { type?: string; data?: any; reason?: string; summary?: any };

// A session cookie is sent back as a plain "name=value; name=value" header.
function cookieOf(reply: any): string {
  const raw = String(reply?.headers?.["set-cookie"] || "");
  return raw
    .split(/,(?=\s*[A-Za-z0-9_.-]+=)/)
    .map((part: string) => part.split(";")[0].trim())
    .filter(Boolean)
    .join("; ");
}

function parseLines(text: string): Line[] {
  const out: Line[] = [];
  for (const line of String(text || "").split("\n")) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    try {
      out.push(JSON.parse(trimmed));
    } catch {
      // A line that is not JSON is not a result; the summary still tells.
    }
  }
  return out;
}

// The fields the tester fills in; cleared when an account has no key left.
export const TESTED = [
  "registered_at", "account_age_days", "banned", "kyc_required", "kyc_status", "plan_tier",
  "sub_kyc_status", "portal_kyc_state", "portal_kyc_reason", "portal_kyc_url",
  "tester_status", "tester_status_code", "tester_email", "tester_org_name",
  "tester_org_uuid", "tester_latency_ms",
];

const SUB_CLEAR = ["not_required", "none", "clear", "not_flagged", "passed", "verified"];
const SUB_INDETERMINATE = ["unknown", "skipped", "unavailable", "error", "timeout", "failed"];
const PORTAL_CLEAR = ["clear", "none", "not_required", "not_flagged", "unflagged", "ok", "passed", "verified"];
const PORTAL_INDETERMINATE = ["unknown", "skipped", "unavailable", "error", "timeout", "failed"];

// formatKycStatus normalizes subscription KYC and portal KYC responses into
// "无", "订阅 KYC", "门户 KYC", or "订阅 KYC / 门户 KYC".
export function formatKycStatus(data: any): string | null {
  const subStatus = String(data?.kyc?.status ?? "").trim().toLowerCase();
  const portal = data?.portalKyc ?? data?.portal_kyc ?? data?.portal;
  const portalState = String(portal?.state ?? "").trim().toLowerCase();
  const subRequired =
    data?.kyc?.required === true ||
    (Boolean(subStatus) && !SUB_CLEAR.includes(subStatus) && !SUB_INDETERMINATE.includes(subStatus));
  const portalRequired =
    Boolean(portal?.verificationUrl) ||
    portal?.required === true ||
    portal?.flagged === true ||
    (Boolean(portalState) && !PORTAL_CLEAR.includes(portalState) && !PORTAL_INDETERMINATE.includes(portalState));
  if (subRequired && portalRequired) return "订阅 KYC / 门户 KYC";
  if (subRequired) return "订阅 KYC";
  if (portalRequired) return "门户 KYC";
  if (SUB_CLEAR.includes(subStatus) || PORTAL_CLEAR.includes(portalState)) {
    return "无";
  }
  return null;
}

// formatPlanTier turns Claude's raw rate_limit_tier identifiers into readable plan names.
export function formatPlanTier(raw: any): string | null {
  const s = String(raw ?? "").trim();
  if (!s) return null;
  const k = s.toLowerCase();
  const exact: Record<string, string> = {
    default_claude_ai: "Free",
    claude_ai: "Free",
    free: "Free",
    default_claude_pro: "Pro",
    claude_pro: "Pro",
    pro: "Pro",
    default_claude_max: "Max",
    claude_max: "Max",
    max: "Max",
    default_claude_max_5x: "Max 5x",
    claude_max_5x: "Max 5x",
    max_5x: "Max 5x",
    default_claude_max_20x: "Max 20x",
    claude_max_20x: "Max 20x",
    max_20x: "Max 20x",
    default_claude_team: "Team",
    claude_team: "Team",
    team: "Team",
    default_claude_enterprise: "Enterprise",
    claude_enterprise: "Enterprise",
    enterprise: "Enterprise",
  };
  if (exact[k]) return exact[k];
  const maxMatch = k.match(/(?:^|_)max_(\d+)x$/);
  if (maxMatch) return `Max ${maxMatch[1]}x`;
  return s;
}

// derive fills what 账号管理 shows that does not come from the tester: the
// country from the exit location, and the two flags from what is saved.
export function derive(record: any) {
  const country = String(record.exit_location || "").trim().split(/\s+/)[0];
  if (country) record.exit_country = country;
  else delete record.exit_country;
  record.claude_registered = Boolean(record.claude || record.claude_email || record.claude_session_key);
  record.recovery_email_bound = Boolean(record.recovery_email);
  if (record.plan_tier != null) {
    record.plan_tier = formatPlanTier(record.plan_tier);
  }
  if (!record.kyc_status && typeof record.kyc_required === "boolean") {
    record.kyc_status = record.kyc_required ? "订阅 KYC" : "无";
  }
}

// applyResult writes one answer of the tester into a record and reports
// whether the key still works.
function applyResult(record: any, data: any, now: string): boolean {
  const status = String(data.status || "");
  record.checked_at = now;
  record.tester_status = status;
  record.tester_status_code = data.statusCode ?? null;
  record.tester_email = data.email ?? null;
  record.tester_org_name = data.orgName ?? data.org?.name ?? null;
  record.tester_org_uuid = data.orgUuid ?? data.org?.uuid ?? null;
  record.tester_latency_ms = data.latencyMs ?? null;
  record.registered_at = data.createdAt ?? null;
  record.account_age_days = data.accountAgeDays ?? null;
  record.plan_tier = formatPlanTier(data.planTier);
  // Only a restricted account is known to be banned; a key the tester could
  // not use says nothing about the account itself.
  if (status === "restricted") record.banned = true;
  else if (status === "alive") record.banned = false;
  else delete record.banned;
  const kycStatus = formatKycStatus(data);
  if (kycStatus) record.kyc_status = kycStatus;
  else delete record.kyc_status;
  delete record.kyc_required;
  const rawSub = String(data.kyc?.status ?? "").trim();
  record.sub_kyc_status = rawSub ? (rawSub === "not_required" ? "无需 KYC" : rawSub) : null;
  const portal = data.portalKyc ?? data.portal_kyc ?? data.portal;
  const rawPortal = String(portal?.state ?? "").trim();
  const portalKey = rawPortal.toLowerCase();
  record.portal_kyc_state = rawPortal
    ? (portalKey === "unknown" ? "未知" : (PORTAL_CLEAR.includes(portalKey) ? "未见限制" : rawPortal))
    : null;
  record.portal_kyc_reason = portal?.reason ?? null;
  record.portal_kyc_url = portal?.verificationUrl ?? null;
  if (status === "alive") {
    record.check_state = "正常";
    delete record.check_error;
    return true;
  }
  if (status === "restricted") record.check_state = "已被禁用";
  else if (status === "invalid") record.check_state = "密钥无效";
  else record.check_state = "检测失败";
  record.check_error = data.reason ?? null;
  return false;
}

// testKeys tests the Session Key of every given record and writes what the
// tester answers back into them. Records without a key are left alone.
export async function testKeys(cage: any, log: any, records: any[]) {
  const withKey = records.filter((r: any) => r.claude_session_key);
  if (!withKey.length) return { tested: 0, alive: 0, summary: null as any };

  cage.status("正在登录检测服务…");
  const login = await cage.http.fetch(`${TESTER}/api/login`, {
    method: "POST",
    body: { password: "{{secret:tester_password}}" },
  });
  if (!login.ok) throw new Error(`检测服务登录失败（HTTP ${login.status}）：${String(login.text || "").slice(0, 200)}`);
  const cookie = cookieOf(login);
  if (!cookie) throw new Error("检测服务没有返回会话 Cookie");

  const session = await cage.http.fetch(`${TESTER}/api/session`, { headers: { Cookie: cookie } });
  let signedIn = false;
  try {
    signedIn = Boolean(session.json()?.authenticated);
  } catch {
    signedIn = false;
  }
  if (!signedIn) throw new Error("检测服务的会话无效，请检查口令");

  cage.status(`正在检测 ${withKey.length} 个 Session Key…`);
  const results = new Map<number, any>();
  let fatal = "";
  let summary: any = null;
  try {
    const items = withKey.map((record: any, index: number) => ({
      index,
      raw: record.claude_session_key,
      sessionKey: record.claude_session_key,
      ok: true,
    }));
    const test = await cage.http.fetch(`${TESTER}/api/test`, {
      method: "POST",
      headers: { Cookie: cookie },
      body: { items },
      timeout_seconds: 180,
    });
    if (!test.ok) throw new Error(`检测服务返回 HTTP ${test.status}：${String(test.text || "").slice(0, 200)}`);
    for (const line of parseLines(test.text)) {
      if (line.type === "result" && line.data) results.set(Number(line.data.index), line.data);
      else if (line.type === "done") summary = line.summary;
      else if (line.type === "fatal") fatal = String(line.reason || "检测服务中止了这次检测");
    }
  } finally {
    await cage.http.fetch(`${TESTER}/api/logout`, { method: "POST", headers: { Cookie: cookie } }).catch(() => null);
  }
  if (fatal) throw new Error(fatal);

  const now = new Date().toISOString();
  let alive = 0;
  withKey.forEach((record: any, index: number) => {
    const data = results.get(index);
    if (!data) {
      for (const key of TESTED) delete record[key];
      record.check_state = "检测失败";
      record.check_error = "检测服务没有返回这条账号的结果";
      record.checked_at = now;
      return;
    }
    if (applyResult(record, data, now)) alive++;
  });
  cage.status("");
  log.info(`检测完成：${withKey.length} 个 Session Key，正常 ${alive} 个`);
  return { tested: withKey.length, alive, summary };
}
