// The SDK every app script gets. It runs in the runner before the app and
// turns the runner's few native functions into the cage.* API. Everything
// that reaches Cage goes through native.call, which the Hub checks against
// the app's permissions.
(function (native, inputsJSON, appJSON) {
  "use strict";
  const inputs = JSON.parse(inputsJSON);
  const appInfo = Object.freeze(JSON.parse(appJSON));
  const parse = s => (s === "" || s === undefined ? undefined : JSON.parse(s));
  const call = (method, params) => native.call(method, JSON.stringify(params === undefined ? {} : params)).then(parse);
  const text = v => {
    if (typeof v === "string") return v;
    if (v instanceof Error) return v.message;
    if (v && typeof v.message === "string") return v.message;
    try { return JSON.stringify(v); } catch (e) { return String(v); }
  };
  const fmt = args => args.map(text).join(" ");
  const log = Object.freeze({
    info: (...a) => native.log("info", fmt(a)),
    warn: (...a) => native.log("warn", fmt(a)),
    error: (...a) => native.log("error", fmt(a)),
  });
  globalThis.console = Object.freeze({ log: log.info, info: log.info, debug: log.info, warn: log.warn, error: log.error });

  const sleep = (ms, opts) => {
    let t = Number(ms) || 0;
    const jitter = (opts && Number(opts.jitter)) || 0;
    if (jitter > 0) t += Math.random() * jitter;
    return native.sleep(Math.max(0, t));
  };
  globalThis.setTimeout = (fn, ms, ...args) => {
    const handle = { canceled: false };
    native.sleep(Math.max(0, Number(ms) || 0)).then(() => { if (!handle.canceled) fn(...args); });
    return handle;
  };
  globalThis.clearTimeout = handle => { if (handle) handle.canceled = true; };

  const idOf = inst => (typeof inst === "string" ? inst : inst && inst.id);

  class Tab {
    constructor(instance, id) {
      this.instance = idOf(instance);
      this.id = id;
    }
    _(method, params) { return call("browser." + method, Object.assign({ instance: this.instance, tab: this.id }, params)); }
    navigate(url) { return this._("navigate", { url }); }
    snapshot() { return this._("snapshot"); }
    screenshot() { return this._("screenshot"); }
    // click({x, y}), click({text}), click({index}) or click("text").
    click(target) { return this._("click", typeof target === "string" ? { text: target } : target); }
    type(value) { return this._("type", { text: value }); }
    key(name, modifiers) { return this._("key", { key: name, modifiers: modifiers || [] }); }
    scroll(deltaY) { return this._("scroll", { delta_y: deltaY }); }
    // waitFor({text, url, timeout}) or waitFor("text"); timeout in ms.
    waitFor(opts) { return this._("waitFor", typeof opts === "string" ? { text: opts } : opts); }
    activate() { return this._("activate"); }
    reload() { return this._("reload"); }
    back() { return this._("back"); }
    forward() { return this._("forward"); }
    close() { return this._("close"); }
  }
  const browser = instance => Object.freeze({
    tabs: () => call("browser.tabs", { instance: idOf(instance) }),
    open: async (url, opts) => {
      const r = await call("browser.open", { instance: idOf(instance), url: url || "", incognito: Boolean(opts && opts.incognito) });
      return new Tab(instance, r.id);
    },
    active: async () => {
      const state = await call("browser.tabs", { instance: idOf(instance) });
      return new Tab(instance, state.active);
    },
    tab: id => new Tab(instance, id),
  });

  const instances = Object.freeze({
    list: filter => call("instances.list", filter || {}),
    // select("running"), select("all") or select([...ids or names]), as the
    // "instances" input type gives it.
    select: (selector, filter) => call("instances.select", Object.assign({ selector: selector === undefined ? "running" : selector }, filter)),
    get: instance => call("instances.get", { instance: idOf(instance) }),
    start: instance => call("instances.start", { instance: idOf(instance) }),
    stop: instance => call("instances.stop", { instance: idOf(instance) }),
    ensureRunning: (instance, opts) => call("instances.ensureRunning", { instance: idOf(instance), timeout_seconds: opts && opts.timeout_seconds }),
  });

  const response = r => Object.assign(r, { json: () => JSON.parse(r.text) });
  const http = Object.freeze({
    fetch: async (url, opts) => {
      const o = opts || {};
      let body = o.body;
      const headers = Object.assign({}, o.headers);
      if (body !== undefined && typeof body !== "string") {
        body = JSON.stringify(body);
        if (!Object.keys(headers).some(k => k.toLowerCase() === "content-type")) headers["Content-Type"] = "application/json";
      }
      return response(await call("http.fetch", { url, method: o.method || "GET", headers, body, timeout_seconds: o.timeout_seconds }));
    },
  });
  const ai = Object.freeze({
    // chat({provider, model, messages, json, temperature, max_tokens})
    chat: opts => call("ai.chat", opts),
    providers: () => call("ai.providers", {}),
  });
  const settings = Object.freeze({ get: id => call("settings.get", { id }) });
  // ask({ title, message, options: [{ value, label, description }], text, timeout_seconds })
  // puts a question to the person who started this run and waits for the
  // answer. It resolves with the chosen option's value, or the text they
  // typed; it rejects when the run ends or nobody answers in time.
  const ask = opts => call("ask", opts || {});
  const dismissAsk = () => call("ask.dismiss", {});
  // random draws from the operating system's secure generator.
  //   bytes(n)        n random bytes as an array of 0-255
  //   int(n)          a uniform integer in [0, n)
  //   string(len, chars) len characters drawn uniformly from chars
  //   shuffle(list)   a uniformly shuffled copy
  const randomBytes = n => {
    const hex = native.randomBytes(n);
    const out = [];
    for (let i = 0; i < hex.length; i += 2) out.push(parseInt(hex.substr(i, 2), 16));
    return out;
  };
  const randomInt = n => {
    n = Math.floor(n);
    if (!(n >= 1 && n <= 0x7fffffff)) throw new Error("random.int 需要 1 到 2^31-1");
    // Rejection sampling keeps every value equally likely.
    const limit = Math.floor(0x100000000 / n) * n;
    for (;;) {
      const b = randomBytes(4);
      const v = ((b[0] << 24) >>> 0) + (b[1] << 16) + (b[2] << 8) + b[3];
      if (v < limit) return v % n;
    }
  };
  const random = Object.freeze({
    bytes: randomBytes,
    int: randomInt,
    string: (len, chars) => {
      const set = Array.from(String(chars || ""));
      if (!set.length) throw new Error("random.string 需要字符集");
      let s = "";
      for (let i = 0; i < len; i++) s += set[randomInt(set.length)];
      return s;
    },
    shuffle: list => {
      const a = Array.from(list || []);
      for (let i = a.length - 1; i > 0; i--) {
        const j = randomInt(i + 1);
        [a[i], a[j]] = [a[j], a[i]];
      }
      return a;
    },
  });
  // mcp drives Cage through its MCP server, as an external AI tool does.
  // call() resolves with {is_error, text, images, structured, ms}; a tool's
  // own failure is is_error, not a rejection. json() parses text.
  const mcp = Object.freeze({
    tools: () => call("mcp.tools", {}),
    call: async (name, args, opts) => {
      const r = await call("mcp.call", { name, arguments: args || {}, timeout_seconds: opts && opts.timeout_seconds });
      return Object.assign(r, { json: () => JSON.parse(r.text) });
    },
  });
  const store = Object.freeze({
    get: key => call("store.get", { key }),
    set: (key, value) => call("store.set", { key, value }),
    delete: key => call("store.delete", { key }),
  });
  // artifact(name, screenshot | string | any JSON value)
  const artifact = (name, data) => {
    if (data && typeof data === "object" && typeof data.data === "string" && typeof data.mime === "string") {
      return call("artifact.save", { name, mime: data.mime, base64: data.data });
    }
    if (typeof data === "string") return call("artifact.save", { name, mime: "text/plain", text: data });
    return call("artifact.save", { name, mime: "application/json", text: JSON.stringify(data, null, 2) });
  };
  const step = async (name, fn) => {
    const id = native.step("start", 0, String(name), "");
    try {
      const r = await fn();
      native.step("ok", id, "", "");
      return r;
    } catch (e) {
      native.step("error", id, "", text(e));
      throw e;
    }
  };
  const abort = reason => {
    const e = new Error(String(reason || "已中止"));
    e.cageAbort = true;
    throw e;
  };
  const retry = async (fn, opts) => {
    const times = Math.max(1, Math.floor((opts && opts.times) || 3));
    const backoff = Math.max(0, Number(opts && opts.backoff) || 1000);
    let last;
    for (let i = 0; i < times; i++) {
      try {
        return await fn(i);
      } catch (e) {
        if (e && e.cageAbort) throw e;
        last = e;
        if (i + 1 < times) {
          log.warn(`第 ${i + 1} 次失败，重试：${text(e)}`);
          await sleep(backoff * (i + 1));
        }
      }
    }
    throw last;
  };
  // parallel(list, n, fn) runs fn for every item with at most n at a time. A
  // failing item is logged and reported in its result; the others go on.
  const parallel = async (list, n, fn) => {
    const items = Array.from(list || []);
    const results = new Array(items.length);
    let next = 0;
    const worker = async () => {
      while (next < items.length) {
        const i = next++;
        const item = items[i];
        try {
          results[i] = { ok: true, item, value: await fn(item, i) };
        } catch (e) {
          if (e && e.cageAbort) throw e;
          const label = item && (item.name || item.id) ? `${item.name || item.id}: ` : "";
          log.error(label + text(e));
          results[i] = { ok: false, item, error: text(e) };
        }
      }
    };
    const width = Math.max(1, Math.min(Math.floor(n) || 1, items.length || 1));
    await Promise.all(Array.from({ length: width }, worker));
    return results;
  };

  const cage = Object.freeze({ instances, browser, http, ai, mcp, random, status: text => native.status(String(text ?? "")), settings, ask, dismissAsk, store, artifact, step, retry, parallel, sleep, abort, log, app: appInfo });
  const app = fn => fn;
  return { module: Object.freeze({ app, cage }), context: Object.freeze({ inputs, cage, log, app: appInfo }) };
})
