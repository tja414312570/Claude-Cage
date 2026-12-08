import test from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_RECOVERY_DOMAIN,
  DEFAULT_RECOVERY_TEMPLATE,
  extractVerificationCode,
  findProtonRecoveryVerifyLink,
  formatRecoveryEmail,
  resolveRecoveryConfig,
  takeTab,
  waitForBrowserHumanVerification,
} from "./browser-env.ts";

test("formatRecoveryEmail defaults to <username>@iyanan.uk", () => {
  assert.equal(DEFAULT_RECOVERY_DOMAIN, "iyanan.uk");
  assert.equal(DEFAULT_RECOVERY_TEMPLATE, "{username}@iyanan.uk");
  assert.equal(formatRecoveryEmail("axyuge328888"), "axyuge328888@iyanan.uk");
  assert.equal(formatRecoveryEmail("axyuge328888@proton.me"), "axyuge328888@iyanan.uk");
  assert.equal(formatRecoveryEmail("axyuge328888", "@example.org"), "axyuge328888@example.org");
  assert.equal(formatRecoveryEmail("axyuge328888", "rec+{username}@iyanan.uk"), "rec+axyuge328888@iyanan.uk");
  assert.equal(formatRecoveryEmail("axyuge328888", "fixed@gmail.com"), "fixed@gmail.com");
});

test("resolveRecoveryConfig pairs {username}@iyanan.uk with connected Gmail account", async () => {
  const logs = [];
  const cage = {
    settings: { get: async () => "" },
    mcp: {
      call: async (tool) => {
        if (tool === "mail_accounts") {
          return {
            text: JSON.stringify({
              accounts: [{ email: "tja414312570@gmail.com", connected: true }],
            }),
          };
        }
        return { text: "{}" };
      },
    },
  };
  const cfg = await resolveRecoveryConfig(cage, { info: m => logs.push(m) });
  assert.equal(cfg.mailAccount, "tja414312570@gmail.com");
  assert.equal(cfg.template, "{username}@iyanan.uk");
  assert.equal(cfg.forUsername("axyuge328888"), "axyuge328888@iyanan.uk");
  assert.ok(logs.some(l => l.includes("{username}@iyanan.uk") && l.includes("tja414312570@gmail.com")));
});

test("resolveRecoveryConfig supports @domain override while reading from connected Gmail", async () => {
  const cage = {
    settings: { get: async () => "@custom.uk" },
    mcp: {
      call: async () => ({
        text: JSON.stringify([{ email: "receiver@gmail.com", connected: true }]),
      }),
    },
  };
  const cfg = await resolveRecoveryConfig(cage, null);
  assert.equal(cfg.mailAccount, "receiver@gmail.com");
  assert.equal(cfg.template, "{username}@custom.uk");
  assert.equal(cfg.forUsername("user123@proton.me"), "user123@custom.uk");
});

test("findProtonRecoveryVerifyLink finds forwarded verification mail in connected Gmail", async () => {
  const now = Date.now();
  let searchedArgs = null;
  const cage = {
    mcp: {
      call: async (tool, args) => {
        if (tool === "mail_search") {
          searchedArgs = args;
          return {
            text: JSON.stringify({
              messages: [
                {
                  id: "m1",
                  date: new Date(now).toISOString(),
                  subject: "Fwd: Verify your recovery email",
                  snippet: "Confirmation for axyuge328888@iyanan.uk",
                },
              ],
            }),
          };
        }
        if (tool === "mail_read") {
          return {
            text: JSON.stringify({
              to: "tja414312570@gmail.com",
              body: "To confirm axyuge328888@iyanan.uk open https://account.proton.me/verify-email?token=abc123",
            }),
          };
        }
        return { text: "{}" };
      },
    },
  };
  const hit = await findProtonRecoveryVerifyLink(
    cage,
    "tja414312570@gmail.com",
    "axyuge328888@iyanan.uk",
    "axyuge328888",
    now - 5000,
  );
  assert.equal(searchedArgs.account, "tja414312570@gmail.com");
  assert.ok(searchedArgs.query.includes("newer_than:1h"));
  assert.equal(hit?.link, "https://account.proton.me/verify-email?token=abc123");
});

test("extractVerificationCode extracts 6-digit Proton human-verification codes", () => {
  assert.equal(extractVerificationCode("Your Proton verification code is 482913."), "482913");
  assert.equal(extractVerificationCode("認証コード: 739104（有効期限10分）"), "739104");
  assert.equal(extractVerificationCode("No code here 12345"), "");
});

test("createProtonEmailVerifier fills <username>@iyanan.uk and submits code from Gmail", async () => {
  const { extractVerificationCode: _, findProtonVerificationCode: __, ...rest } = await import("./browser-env.ts");
  const clicks = [];
  const types = [];
  let stage = "email_form";
  const cage = {
    sleep: async () => {},
    mcp: {
      call: async (tool, args) => {
        if (tool === "browser_click") {
          clicks.push([args.x, args.y]);
          if (args.x === 500 && args.y === 400) stage = "code_form";
          return { text: "{}" };
        }
        if (tool === "browser_type") {
          types.push(args.text);
          return { text: "{}" };
        }
        if (tool === "browser_key") return { text: "{}" };
        if (tool === "browser_snapshot") {
          return {
            text: JSON.stringify({
              text: "Human Verification",
              elements: [
                { tag: "input", type: "email", label: "Email", x: 500, y: 300 },
                { tag: "button", type: "submit", label: "認証コードを取得", x: 500, y: 400 },
              ],
            }),
          };
        }
        if (tool === "mail_search") {
          return {
            text: JSON.stringify({
              messages: [{ id: "hv1", date: new Date().toISOString(), subject: "Proton Verification Code", snippet: "Code for ippt037706@iyanan.uk: 918273" }],
            }),
          };
        }
        if (tool === "mail_read") {
          return { text: JSON.stringify({ to: "tja414312570@gmail.com", body: "Proton verification code: 918273" }) };
        }
        return { text: "{}" };
      },
    },
  };
  const step = rest.createProtonEmailVerifier({
    cage,
    log: { info: () => {} },
    inst: { id: "inst-1", name: "日本-10" },
    tab: "t1",
    email: "ippt037706@iyanan.uk",
    mailAccount: "tja414312570@gmail.com",
    username: "ippt037706",
  });
  // Step 1: email form visible -> fills email & clicks Get verification code
  const acted1 = await step({
    text: "Human Verification",
    elements: [
      { tag: "input", type: "email", label: "Email", x: 500, y: 300 },
      { tag: "button", type: "submit", label: "認証コードを取得", x: 500, y: 400 },
    ],
  });
  assert.equal(acted1, true);
  assert.equal(types[0], "ippt037706@iyanan.uk");
  assert.equal(stage, "code_form");

  // Step 2: code form visible -> searches Gmail and submits code
  const acted2 = await step({
    text: "Human Verification\n認証コードを入力してください",
    elements: [
      { tag: "input", type: "text", label: "認証コード", x: 500, y: 320 },
      { tag: "button", type: "submit", label: "検証", x: 500, y: 420 },
    ],
  });
  assert.equal(acted2, true);
  assert.equal(types[1], "918273");
  assert.ok(clicks.some(([x, y]) => x === 500 && y === 420));
});

test("takeTab never reuses a tab listed in keep even when its host matches", async () => {
  const opened = [];
  const navigated = [];
  const cage = {
    mcp: {
      call: async (tool, args) => {
        if (tool === "browser_tabs") {
          return {
            text: JSON.stringify({
              tabs: [{ id: "ptab", kind: "web", url: "https://account.proton.me/u/1/mail/recovery/email" }],
            }),
          };
        }
        if (tool === "browser_open") {
          opened.push(args.url);
          return { text: JSON.stringify({ id: "vtab" }) };
        }
        if (tool === "browser_navigate") {
          navigated.push(args);
          return { text: "{}" };
        }
        return { text: "{}" };
      },
    },
  };
  const id = await takeTab(
    cage,
    { info: () => {} },
    { id: "inst-1", name: "日本-11" },
    "https://account.proton.me/verify?token=xyz",
    /(^|\.)proton\.me$/,
    ["ptab"],
  );
  assert.equal(id, "vtab");
  assert.equal(opened.length, 1);
  assert.equal(navigated.every(n => n.tab !== "ptab"), true);
});

test("waitForBrowserHumanVerification keeps polling every 3s without busy-spin and posts follow-up prompt after 'opened'", async () => {
  const asks = [];
  const sleeps = [];
  let dismissed = 0;
  let snapCount = 0;
  let resolveSecondAsk;

  const cage = {
    status: () => {},
    sleep: async ms => {
      sleeps.push(ms);
    },
    ask: opts => {
      asks.push(opts.title);
      if (asks.length === 1) {
        return Promise.resolve("opened");
      }
      return new Promise(resolve => {
        resolveSecondAsk = resolve;
      });
    },
    dismissAsk: async () => {
      dismissed += 1;
      resolveSecondAsk?.("");
    },
    mcp: {
      call: async tool => {
        if (tool === "browser_snapshot") {
          snapCount += 1;
          if (snapCount < 3) {
            return { text: JSON.stringify({ text: "Human Verification", elements: [] }) };
          }
          return { text: JSON.stringify({ text: "Save your recovery phrase", elements: [] }) };
        }
        return { text: "{}" };
      },
    },
  };

  await waitForBrowserHumanVerification({
    cage,
    log: { info: () => {}, warn: () => {} },
    inst: { id: "inst-8", name: "日本-08" },
    tab: "t1",
    site: "Proton",
    message: "need human verification",
    shown: p => /Human Verification/.test(p?.text || ""),
  });

  assert.equal(asks.length, 2);
  assert.equal(asks[0], "需要人工操作");
  assert.equal(asks[1], "等待完成人机验证");
  assert.ok(sleeps.filter(ms => ms === 3000).length >= 2, `expected 3000ms sleeps, got ${JSON.stringify(sleeps)}`);
  assert.equal(dismissed, 1);
});
