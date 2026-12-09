const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

const MAX_STORAGE_BYTES = 768 * 1024;

function normalizeOrigin(raw) {
  let u;
  try {
    u = new URL(String(raw || "").trim());
  } catch {
    throw new Error(`Origin 无效: ${raw}`);
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") {
    throw new Error(`Origin 必须为 http 或 https: ${raw}`);
  }
  return u.origin;
}

function matchesDomains(cookieDomain, domains) {
  const c = String(cookieDomain || "").trim().toLowerCase().replace(/^\./, "");
  if (!c) return false;
  return domains.some(raw => {
    const d = String(raw || "").trim().toLowerCase().replace(/^\./, "");
    return Boolean(d) && (c === d || c.endsWith("." + d));
  });
}

function buildCookieParam(cookie) {
  const name = String(cookie?.name || "");
  const value = String(cookie?.value ?? "");
  const domain = String(cookie?.domain || "").trim().toLowerCase();
  const path = String(cookie?.path || "/");
  if (!name || !domain || !path.startsWith("/")) return null;
  if (cookie?.partitionKey || cookie?.partitionKeyOpaque || cookie?.partitioned) return null;
  const expires = typeof cookie?.expires === "number" && Number.isFinite(cookie.expires) ? cookie.expires : 0;
  if (expires > 0 && expires <= Date.now() / 1000) return null;
  const secure = Boolean(cookie?.secure);
  const httpOnly = Boolean(cookie?.httpOnly);
  const sameSite = ["Strict", "Lax", "None"].includes(cookie?.sameSite) ? cookie.sameSite : "";
  if (sameSite === "None" && !secure) return null;
  return {
    name,
    value,
    domain,
    path,
    secure,
    httpOnly,
    ...(sameSite ? { sameSite } : {}),
    ...(expires > 0 && !cookie?.session ? { expires } : {}),
    sourceScheme: secure ? "Secure" : "NonSecure",
  };
}

async function readOriginStorage(cdp, sid) {
  const res = await cdp("Runtime.evaluate", {
    expression: `(() => {
      const read = store => {
        const out = {};
        if (!store) return out;
        for (let i = 0; i < store.length; i++) {
          const k = store.key(i);
          if (typeof k === "string") {
            const v = store.getItem(k);
            if (typeof v === "string") out[k] = v;
          }
        }
        return out;
      };
      return {
        origin: location.origin,
        localStorage: read(window.localStorage),
        sessionStorage: read(window.sessionStorage),
      };
    })()`,
    returnByValue: true,
  }, sid);
  if (res?.exceptionDetails) {
    throw new Error(res.exceptionDetails.exception?.description || res.exceptionDetails.text || "读取站点存储失败");
  }
  const val = res?.result?.value || {};
  return {
    origin: String(val.origin || ""),
    localStorage: val.localStorage && typeof val.localStorage === "object" ? val.localStorage : {},
    sessionStorage: val.sessionStorage && typeof val.sessionStorage === "object" ? val.sessionStorage : {},
  };
}

async function writeOriginStorage(cdp, sid, ls, ss) {
  const payload = JSON.stringify({
    ls: ls && typeof ls === "object" ? ls : {},
    ss: ss && typeof ss === "object" ? ss : {},
  });
  const res = await cdp("Runtime.evaluate", {
    expression: `(() => {
      const data = ${payload};
      let lsCount = 0;
      let ssCount = 0;
      for (const [k, v] of Object.entries(data.ls || {})) {
        if (typeof v === "string") {
          window.localStorage.setItem(k, v);
          lsCount++;
        }
      }
      for (const [k, v] of Object.entries(data.ss || {})) {
        if (typeof v === "string") {
          window.sessionStorage.setItem(k, v);
          ssCount++;
        }
      }
      return { origin: location.origin, lsCount, ssCount };
    })()`,
    returnByValue: true,
  }, sid);
  if (res?.exceptionDetails) {
    throw new Error(res.exceptionDetails.exception?.description || res.exceptionDetails.text || "写入站点存储失败");
  }
  const val = res?.result?.value || {};
  return {
    origin: String(val.origin || ""),
    lsCount: Number(val.lsCount || 0),
    ssCount: Number(val.ssCount || 0),
  };
}

async function waitForOriginReady(cdp, sid, origin, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const res = await cdp("Runtime.evaluate", {
      expression: `JSON.stringify({ origin: location.origin, ready: document.readyState })`,
      returnByValue: true,
    }, sid).catch(() => null);
    try {
      const parsed = JSON.parse(res?.result?.value || "{}");
      if (parsed.origin === origin && parsed.ready && parsed.ready !== "loading") {
        return true;
      }
    } catch {}
    await sleep(250);
  }
  return false;
}

async function withOriginSession(cdp, session, context, origin, fn, { reuseTabId = "", alreadyAtOrigin = false, auditExclusions = null } = {}) {
  if (reuseTabId) {
    const sid = await session(reuseTabId);
    if (alreadyAtOrigin) {
      return await fn(sid);
    }
    const candidates = [`${origin}/robots.txt`, `${origin}/favicon.ico`];
    let ready = false;
    for (const navUrl of candidates) {
      await cdp("Page.navigate", { url: navUrl }, sid, 30000);
      ready = await waitForOriginReady(cdp, sid, origin, 10000);
      if (ready) break;
    }
    if (!ready) throw new Error(`无法加载同源页面以写入会话状态: ${origin}`);
    const out = await fn(sid);
    await cdp("Page.navigate", { url: `${origin}/` }, sid, 30000).catch(() => {});
    return out;
  }

  const { targetId: tempId } = await cdp("Target.createTarget", {
    url: `${origin}/robots.txt`,
    background: true,
    ...(context.browserContextId ? { browserContextId: context.browserContextId } : {}),
  });
  if (auditExclusions && tempId) auditExclusions.add(tempId);
  try {
    const { sessionId: tempSid } = await cdp("Target.attachToTarget", { targetId: tempId, flatten: true });
    let ready = await waitForOriginReady(cdp, tempSid, origin, 8000);
    if (!ready) {
      await cdp("Page.navigate", { url: `${origin}/favicon.ico` }, tempSid, 30000);
      ready = await waitForOriginReady(cdp, tempSid, origin, 8000);
    }
    if (!ready) throw new Error(`临时标签页未能停留在目标源: ${origin}`);
    return await fn(tempSid);
  } finally {
    await cdp("Target.closeTarget", { targetId: tempId }).catch(() => {});
    if (auditExclusions && tempId) auditExclusions.delete(tempId);
  }
}

export async function browserSessionState(cdp, session, targets, tab, input, auditExclusions = null) {
  if (!tab || tab.login) throw new Error("当前标签不可管理会话状态");
  const mode = String(input?.mode || "").trim();
  if (mode !== "export" && mode !== "import") {
    throw new Error("会话状态操作无效，mode 必须为 export 或 import");
  }
  const context = tab.browserContextId ? { browserContextId: tab.browserContextId } : {};

  if (mode === "export") {
    const domains = Array.isArray(input.domains)
      ? input.domains.map(d => String(d || "").trim()).filter(Boolean)
      : [];
    if (!domains.length || domains.length > 10) {
      throw new Error("export 必须提供 1 到 10 个目标域名");
    }
    for (const rawDomain of domains) {
      const clean = rawDomain.replace(/^\.+/, "").toLowerCase();
      const labels = clean.split(".");
      if (labels.length < 2 || labels.some(part => !part)) {
        throw new Error(`目标域名格式无效: ${rawDomain}`);
      }
    }
    const rawOrigins = Array.isArray(input.origins) ? input.origins : [];
    if (rawOrigins.length > 10) {
      throw new Error("export 最多支持 10 个源");
    }
    const origins = [...new Set(rawOrigins.map(normalizeOrigin))];

    const { cookies } = await cdp("Storage.getCookies", context);
    const exportedCookies = (cookies || [])
      .filter(c => !c.partitionKey && !c.partitionKeyOpaque && matchesDomains(c.domain, domains))
      .map(c => ({
        name: c.name,
        value: c.value,
        domain: c.domain,
        path: c.path,
        secure: Boolean(c.secure),
        httpOnly: Boolean(c.httpOnly),
        ...(c.sameSite ? { sameSite: c.sameSite } : {}),
        ...(typeof c.expires === "number" && Number.isFinite(c.expires) && c.expires > 0 ? { expires: c.expires } : {}),
        session: Boolean(c.session),
      }));

    const originMap = {};
    const targetList = targets instanceof Map ? [...targets.values()] : Array.isArray(targets) ? targets : [];
    for (const origin of origins) {
      const existing = targetList.find(t => {
        if (!t || t.login || t.incognito) return false;
        if ((t.browserContextId || "") !== (tab.browserContextId || "")) return false;
        try {
          return new URL(t.url).origin === origin;
        } catch {
          return false;
        }
      });
      const storage = await withOriginSession(
        cdp,
        session,
        context,
        origin,
        sid => readOriginStorage(cdp, sid),
        { ...(existing ? { reuseTabId: existing.targetId, alreadyAtOrigin: true } : {}), auditExclusions },
      );
      originMap[origin] = {
        localStorage: storage.localStorage,
        sessionStorage: storage.sessionStorage,
      };
    }

    const bundle = {
      version: 1,
      exportedAt: new Date().toISOString(),
      cookies: exportedCookies,
      origins: originMap,
    };
    if (Buffer.byteLength(JSON.stringify(bundle), "utf8") > MAX_STORAGE_BYTES) {
      throw new Error("导出的会话状态超出安全大小限制");
    }
    return bundle;
  }

  // mode === "import"
  const state = input?.state;
  if (!state || typeof state !== "object" || Array.isArray(state)) {
    throw new Error("import 缺少有效的 state 对象");
  }
  const rawCookies = Array.isArray(state.cookies) ? state.cookies : [];
  const validCookies = rawCookies.map(buildCookieParam).filter(Boolean);
  if (validCookies.length) {
    await cdp("Storage.setCookies", { cookies: validCookies, ...context });
  }

  const targetOrigin = input?.targetOrigin ? normalizeOrigin(input.targetOrigin) : "";
  const rawOrigins = state.origins && typeof state.origins === "object" && !Array.isArray(state.origins)
    ? Object.entries(state.origins)
    : [];
  const writtenOrigins = {};
  for (const [rawOrigin, data] of rawOrigins) {
    const origin = normalizeOrigin(rawOrigin);
    if (!data || typeof data !== "object") continue;
    const ls = data.localStorage && typeof data.localStorage === "object" ? data.localStorage : {};
    const ss = data.sessionStorage && typeof data.sessionStorage === "object" ? data.sessionStorage : {};
    if (!Object.keys(ls).length && !Object.keys(ss).length) continue;
    const attachSessionStorage = Boolean(tab.targetId && targetOrigin && targetOrigin === origin && Object.keys(ss).length > 0);
    let tabAlreadyAtOrigin = false;
    if (attachSessionStorage && tab.url) {
      try {
        tabAlreadyAtOrigin = new URL(tab.url).origin === origin;
      } catch {}
    }
    const written = await withOriginSession(
      cdp,
      session,
      context,
      origin,
      sid => writeOriginStorage(cdp, sid, ls, ss),
      { ...(attachSessionStorage ? { reuseTabId: tab.targetId, alreadyAtOrigin: tabAlreadyAtOrigin } : {}), auditExclusions },
    );
    writtenOrigins[origin] = { localStorage: written.lsCount, sessionStorage: written.ssCount };
  }

  return {
    ok: true,
    cookies: validCookies.length,
    origins: writtenOrigins,
  };
}
