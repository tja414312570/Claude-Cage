// Page automation for one tab, over the browser agent's CDP pipe. It serves
// the workbench's "automate" action, which MCP clients (cage mcp) call.
//
// What it never does: run caller-supplied JavaScript, read cookies or the
// password vault, or return the value of a password field. Page text comes
// from the page and is untrusted data for whoever reads it.

const MAX_TEXT = 40000;
const MAX_ELEMENTS = 150;
const MAX_TYPED = 8192;
const MAX_IMAGE = 700000; // base64 characters; the workbench caps replies at 1 MiB

const keys = {
  Enter: { code: "Enter", vk: 13, text: "\r" },
  Tab: { code: "Tab", vk: 9 },
  Escape: { code: "Escape", vk: 27 },
  Backspace: { code: "Backspace", vk: 8 },
  Delete: { code: "Delete", vk: 46 },
  ArrowUp: { code: "ArrowUp", vk: 38 },
  ArrowDown: { code: "ArrowDown", vk: 40 },
  ArrowLeft: { code: "ArrowLeft", vk: 37 },
  ArrowRight: { code: "ArrowRight", vk: 39 },
  PageUp: { code: "PageUp", vk: 33 },
  PageDown: { code: "PageDown", vk: 34 },
  Home: { code: "Home", vk: 36 },
  End: { code: "End", vk: 35 },
  " ": { code: "Space", vk: 32, text: " " },
};
const modifierBits = { alt: 1, ctrl: 2, shift: 8 };
// Editing shortcuts: only with ctrl, and only these letters.
const shortcutCommands = { a: "selectAll", c: "copy", x: "cut", v: "paste", z: "undo" };

// Runs in the page. Plain data in, plain data out.
function collect(limits) {
  const visible = el => {
    const r = el.getBoundingClientRect();
    if (r.width < 2 || r.height < 2) return false;
    const s = getComputedStyle(el);
    return s.visibility !== "hidden" && s.display !== "none" && r.bottom > 0 && r.right > 0 &&
      r.top < innerHeight && r.left < innerWidth;
  };
  const clip = (text, n) => String(text ?? "").replace(/\s+/g, " ").trim().slice(0, n);
  const picked = document.querySelectorAll(
    "a[href],button,input,select,textarea,summary,[role=button],[role=link],[role=checkbox],[role=tab],[role=menuitem],[contenteditable=true],[onclick],iframe");
  const elements = [];
  // Human checks (Arkose, hCaptcha, …) render in cross-origin iframes whose
  // text the main frame cannot read; their presence is the only signal.
  const frames = [];
  for (const el of picked) {
    if (el.tagName === "IFRAME") {
      if (frames.length < 10 && visible(el)) frames.push(clip(el.src || el.getAttribute("src") || "", 200));
      continue;
    }
    if (elements.length >= limits.elements) break;
    if (el.disabled || el.type === "hidden" || !visible(el)) continue;
    const r = el.getBoundingClientRect();
    const type = el.type || el.getAttribute("role") || "";
    // A password field's label never falls back to what was typed into it.
    const secret = el.tagName === "INPUT" && type === "password";
    const item = {
      index: elements.length,
      tag: el.tagName.toLowerCase(),
      type,
      label: clip(secret
        ? el.getAttribute("aria-label") || el.placeholder || el.title || el.name
        : el.getAttribute("aria-label") || el.innerText || el.placeholder || el.title || el.name || el.value, 80),
      x: Math.round(Math.min(Math.max(r.left + r.width / 2, 0), innerWidth - 1)),
      y: Math.round(Math.min(Math.max(r.top + r.height / 2, 0), innerHeight - 1)),
    };
    // Custom checkboxes (role=checkbox on a span) report their state through ARIA.
    if (el.tagName !== "INPUT" && (type === "checkbox" || type === "radio" || type === "switch")) {
      const state = el.getAttribute("aria-checked");
      if (state === "true" || state === "false") item.checked = state === "true";
    }
    if (el.tagName === "A") item.href = clip(el.href, 200);
    if (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT") {
      if (type === "password") item.secret = true;
      else if (type === "checkbox" || type === "radio") item.checked = el.checked;
      else item.value = clip(el.value, 80);
    }
    elements.push(item);
  }
  const text = (document.body?.innerText || "").slice(0, limits.text);
  return {
    url: location.href,
    title: document.title,
    text,
    textTruncated: (document.body?.innerText || "").length > limits.text,
    elements,
    frames,
    viewport: { width: innerWidth, height: innerHeight, scrollY: Math.round(scrollY), scrollHeight: document.documentElement.scrollHeight },
  };
}

function number(value, name, low, high) {
  if (typeof value !== "number" || !Number.isFinite(value) || value < low || value > high) throw new Error(`${name} 无效`);
  return value;
}

export async function automate(cdp, sid, input) {
  switch (input.op) {
    case "snapshot": {
      const { result, exceptionDetails } = await cdp("Runtime.evaluate", {
        expression: `(${collect.toString()})(${JSON.stringify({ elements: MAX_ELEMENTS, text: MAX_TEXT })})`,
        returnByValue: true,
      }, sid);
      if (exceptionDetails || !result || typeof result.value !== "object") throw new Error("无法读取网页内容");
      return result.value;
    }
    case "screenshot": {
      for (const quality of [60, 30]) {
        const { data } = await cdp("Page.captureScreenshot", { format: "jpeg", quality }, sid);
        if (typeof data === "string" && data.length <= MAX_IMAGE) return { mime: "image/jpeg", data };
      }
      throw new Error("截图过大");
    }
    case "click": {
      const x = number(input.x, "x", 0, 20000), y = number(input.y, "y", 0, 20000);
      const count = input.clickCount === 2 ? 2 : 1;
      const mouse = { x, y, button: "left", clickCount: count };
      await cdp("Input.dispatchMouseEvent", { type: "mouseMoved", x, y }, sid);
      await cdp("Input.dispatchMouseEvent", { ...mouse, type: "mousePressed" }, sid);
      await cdp("Input.dispatchMouseEvent", { ...mouse, type: "mouseReleased" }, sid);
      return { ok: true };
    }
    case "type": {
      if (typeof input.text !== "string" || !input.text || Buffer.byteLength(input.text, "utf8") > MAX_TYPED) throw new Error("输入文字无效");
      await cdp("Input.insertText", { text: input.text }, sid);
      return { ok: true };
    }
    case "key": {
      const mods = Array.isArray(input.modifiers) ? input.modifiers : [];
      let bits = 0;
      for (const m of mods) {
        if (!modifierBits[m]) throw new Error("修饰键无效");
        bits |= modifierBits[m];
      }
      if (typeof input.key === "string" && /^[a-z]$/.test(input.key)) {
        if (!(bits & 2) || !shortcutCommands[input.key]) throw new Error("只支持 Ctrl 加 A、C、X、V、Z");
        const base = { key: input.key, code: "Key" + input.key.toUpperCase(), windowsVirtualKeyCode: input.key.toUpperCase().charCodeAt(0), modifiers: bits };
        await cdp("Input.dispatchKeyEvent", { ...base, type: "rawKeyDown", commands: [shortcutCommands[input.key]] }, sid);
        await cdp("Input.dispatchKeyEvent", { ...base, type: "keyUp" }, sid);
        return { ok: true };
      }
      const known = Object.hasOwn(keys, input.key) ? keys[input.key] : null;
      if (!known) throw new Error("按键无效");
      const base = { key: input.key, code: known.code, windowsVirtualKeyCode: known.vk, modifiers: bits };
      await cdp("Input.dispatchKeyEvent", known.text && !bits ? { ...base, type: "keyDown", text: known.text } : { ...base, type: "rawKeyDown" }, sid);
      await cdp("Input.dispatchKeyEvent", { ...base, type: "keyUp" }, sid);
      return { ok: true };
    }
    case "scroll": {
      const x = number(input.x ?? 10, "x", 0, 20000), y = number(input.y ?? 10, "y", 0, 20000);
      const deltaY = number(input.deltaY, "deltaY", -5000, 5000);
      await cdp("Input.dispatchMouseEvent", { type: "mouseWheel", x, y, deltaX: 0, deltaY }, sid);
      return { ok: true };
    }
    default:
      throw new Error("自动化操作无效");
  }
}
