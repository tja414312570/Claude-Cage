import { callMcp } from "./browser-env.ts";

export type SessionKind = "proton" | "claude";

export interface SessionStateBundle {
  version: number;
  exportedAt: string;
  cookies: any[];
  origins: Record<string, { localStorage: Record<string, string>; sessionStorage: Record<string, string> }>;
}

export const PROTON_DOMAINS = ["proton.me"];
export const PROTON_ORIGINS = ["https://account.proton.me", "https://mail.proton.me"];
export const CLAUDE_DOMAINS = ["claude.ai"];
export const CLAUDE_ORIGINS: string[] = [];

const SESSION_STATES_KEY = "session_states";
const PROTON_NOISE_KEY = /^(unleash:|features-cookie:|unreadCategoryCount$|alreadyRefreshedOnError$|telemetry|metrics)/i;
const PROTON_KEEP_LARGE_KEY = /^(ps-|dr-|KT:)/i;

export function compactSessionBundle(kind: SessionKind, bundle: SessionStateBundle): SessionStateBundle {
  const cookies = Array.isArray(bundle?.cookies) ? bundle.cookies : [];
  if (kind === "claude") {
    return {
      version: bundle.version || 1,
      exportedAt: bundle.exportedAt || new Date().toISOString(),
      cookies,
      origins: {},
    };
  }
  const origins: Record<string, { localStorage: Record<string, string>; sessionStorage: Record<string, string> }> = {};
  for (const [origin, data] of Object.entries(bundle?.origins || {})) {
    if (!data || typeof data !== "object") continue;
    const ls: Record<string, string> = {};
    for (const [k, v] of Object.entries(data.localStorage || {})) {
      if (typeof v !== "string") continue;
      if (PROTON_NOISE_KEY.test(k)) continue;
      if (v.length > 4096 && !PROTON_KEEP_LARGE_KEY.test(k)) continue;
      ls[k] = v;
    }
    const ss: Record<string, string> = {};
    for (const [k, v] of Object.entries(data.sessionStorage || {})) {
      if (typeof v !== "string") continue;
      if (PROTON_NOISE_KEY.test(k)) continue;
      if (v.length > 4096 && !PROTON_KEEP_LARGE_KEY.test(k)) continue;
      ss[k] = v;
    }
    if (Object.keys(ls).length || Object.keys(ss).length) {
      origins[origin] = { localStorage: ls, sessionStorage: ss };
    }
  }
  return {
    version: bundle.version || 1,
    exportedAt: bundle.exportedAt || new Date().toISOString(),
    cookies,
    origins,
  };
}

function isUnsupportedSessionOpError(err: any): boolean {
  const msg = String(err?.message || err || "");
  return /404|not found|unknown operation|unsupported|invalid action|会话状态/i.test(msg);
}

export async function exportSiteSession(
  cage: any,
  log: any,
  inst: any,
  tabId: string,
  kind: SessionKind,
): Promise<SessionStateBundle | null> {
  if (!inst?.id || !tabId) return null;
  const domains = kind === "proton" ? PROTON_DOMAINS : CLAUDE_DOMAINS;
  const origins = kind === "proton" ? PROTON_ORIGINS : CLAUDE_ORIGINS;
  try {
    const res = await callMcp(
      cage,
      "cage_call",
      {
        instance: inst.id,
        operation: "browser.session-state",
        input: {
          id: tabId,
          mode: "export",
          domains,
          origins,
        },
      },
      30,
    );
    if (res && Array.isArray(res.cookies)) {
      return compactSessionBundle(kind, res as SessionStateBundle);
    }
    return null;
  } catch (err: any) {
    if (isUnsupportedSessionOpError(err)) {
      log?.info?.(`${inst?.name || inst.id}：当前实例尚未升级 browser.session-state，跳过 ${kind} 会话导出`);
    } else {
      log?.warn?.(`${inst?.name || inst.id}：导出 ${kind} 会话快照失败（不影响继续）：${err?.message || err}`);
    }
    return null;
  }
}

export async function importSiteSession(
  cage: any,
  log: any,
  inst: any,
  tabId: string,
  bundle: SessionStateBundle | null | undefined,
  targetOrigin?: string,
): Promise<{ ok: boolean; cookies: number; origins: Record<string, any> } | null> {
  if (!inst?.id || !tabId || !bundle || typeof bundle !== "object") return null;
  try {
    const res = await callMcp(
      cage,
      "cage_call",
      {
        instance: inst.id,
        operation: "browser.session-state",
        input: {
          id: tabId,
          mode: "import",
          state: bundle,
          ...(targetOrigin ? { targetOrigin } : {}),
        },
      },
      45,
    );
    return res?.ok ? res : null;
  } catch (err: any) {
    if (isUnsupportedSessionOpError(err)) {
      log?.info?.(`${inst?.name || inst.id}：当前实例尚未升级 browser.session-state，改走常规登录`);
    } else {
      log?.warn?.(`${inst?.name || inst.id}：注入历史会话快照失败（改走常规登录）：${err?.message || err}`);
    }
    return null;
  }
}

export async function saveAccountSession(
  cage: any,
  storeLock: <T>(fn: () => Promise<T>) => Promise<T>,
  username: string,
  kind: SessionKind,
  bundle: SessionStateBundle | null | undefined,
): Promise<boolean> {
  const key = String(username || "").trim().toLowerCase();
  if (!key || !bundle) return false;
  const now = new Date().toISOString();
  const compacted = compactSessionBundle(kind, bundle);
  await storeLock(async () => {
    const states: Record<string, any> = (await cage.store.get(SESSION_STATES_KEY)) || {};
    for (const [u, rec] of Object.entries(states)) {
      if (!rec || typeof rec !== "object") continue;
      if (rec.proton) rec.proton = compactSessionBundle("proton", rec.proton);
      if (rec.claude) rec.claude = compactSessionBundle("claude", rec.claude);
      states[u] = rec;
    }
    const prev = states[key] && typeof states[key] === "object" ? states[key] : {};
    states[key] = {
      ...prev,
      [kind]: compacted,
      updated_at: now,
    };
    await cage.store.set(SESSION_STATES_KEY, states);

    const saved: any[] = (await cage.store.get("accounts")) || [];
    const acc = saved.filter((r: any) => String(r?.username || "").trim().toLowerCase() === key).pop();
    if (acc) {
      if (kind === "proton") acc.proton_session_saved_at = now;
      else acc.claude_session_saved_at = now;
      await cage.store.set("accounts", saved);
    }
  });
  return true;
}

export async function loadAccountSession(
  cage: any,
  username: string,
  kind: SessionKind,
): Promise<SessionStateBundle | null> {
  const key = String(username || "").trim().toLowerCase();
  if (!key) return null;
  const states: Record<string, any> = (await cage.store.get(SESSION_STATES_KEY)) || {};
  const entry = states[key]?.[kind];
  if (entry && typeof entry === "object" && (Array.isArray(entry.cookies) || entry.origins)) {
    return compactSessionBundle(kind, entry as SessionStateBundle);
  }
  return null;
}

export async function deleteAccountSession(
  cage: any,
  storeLock: <T>(fn: () => Promise<T>) => Promise<T>,
  username: string,
): Promise<void> {
  const key = String(username || "").trim().toLowerCase();
  if (!key) return;
  await storeLock(async () => {
    const states: Record<string, any> = (await cage.store.get(SESSION_STATES_KEY)) || {};
    if (key in states) {
      delete states[key];
      await cage.store.set(SESSION_STATES_KEY, states);
    }
  });
}

export function findRememberedProtonAccount(page: any, email: string, username: string) {
  const els: any[] = page?.elements || [];
  const lowerEmail = String(email || "").trim().toLowerCase();
  const lowerUser = String(username || "").trim().toLowerCase();
  const ignored = /^(Add|添加|アカウントを追加|Create|アカウントを作成|Forgot|忘れ|Help|問題|ヘルプ|Sign in|サインイン|Sign up|登録|Remove|削除)/i;
  return els.find((e: any) => {
    if (!e || e.tag === "input") return false;
    const lbl = String(e.label || "").trim();
    if (!lbl || ignored.test(lbl)) return false;
    const lowerLbl = lbl.toLowerCase();
    return (lowerEmail && lowerLbl.includes(lowerEmail)) || (lowerUser && lowerLbl.includes(lowerUser));
  });
}
