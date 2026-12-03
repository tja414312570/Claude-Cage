import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";

const output = new URL("../../output/instances/", import.meta.url);
await fs.mkdir(output, { recursive: true });

const stopped = { service: false, vm: false };
const instances = [
  { id: "default", name: "default", default: true, profile: "/h/.claude-cage", state: { service: true, vm: true }, proxy_port: 17896 },
  { id: "a1b2c3", name: "工作", profile: "/h/.claude-cage/inst/a1b2c3", state: stopped, proxy_port: 17900 },
  { id: "d4e5f6", name: "半成品", cloning: true, cloned_from: "a1b2c3", profile: "/h/.claude-cage/inst/d4e5f6", state: stopped, proxy_port: 17901 },
];
const posts = [];
let current = "default";
let startResult = "pending";

const fixture = await createWorkbench({ viewport: { width: 1100, height: 760 } });
const { page, browser, errors } = fixture;
try {
  await page.route("**/api/instances", async route => {
    const request = route.request();
    if (request.method() === "GET") {
      return route.fulfill({ json: { current, instances: instances.map(item => ({ ...item, current: item.id === current })) } });
    }
    const body = request.postDataJSON();
    posts.push(body);
    const target = instances.find(item => item.id === body.instance);
    if (body.action === "create") {
      if (instances.some(item => item.name === body.name)) return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: `已有名为“${body.name}”的实例` });
      instances.push({ id: "abcdef", name: body.name, profile: "/h/.claude-cage/inst/abcdef", state: stopped, proxy_port: 17902 });
      return route.fulfill({ json: { id: "abcdef", name: body.name } });
    }
    if (body.action === "start") {
      target.operation = { kind: "start", running: true };
      return route.fulfill({ json: { ok: true } });
    }
    if (body.action === "delete") {
      if (body.confirm_name !== target.name) return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: "请输入实例的准确名称以确认删除" });
      instances.splice(instances.indexOf(target), 1);
      return route.fulfill({ json: { ok: true } });
    }
    return route.fulfill({ json: { ok: true } });
  });

  await page.getByRole("button", { name: "实例管理", exact: true }).click();
  const panel = page.locator(".instances-panel");
  await panel.waitFor();
  assert.equal(await page.getByRole("heading", { name: "实例管理" }).count(), 1);
  const rows = panel.locator(".instance-row");
  await rows.nth(2).waitFor();
  assert.equal(await rows.count(), 3);

  // The default instance serves this page: it can only be inspected.
  const defaultRow = rows.nth(0);
  await defaultRow.getByText("默认实例").waitFor();
  await defaultRow.getByText("当前", { exact: true }).waitFor();
  await defaultRow.getByText("运行中").waitFor();
  assert.equal(await defaultRow.locator("button").count(), 0, "the page's own instance offers no actions");

  // A stopped instance can start, copy, rename and be deleted.
  const work = rows.nth(1);
  await work.getByText("已停止").waitFor();
  await work.getByText("代理端口 17900").waitFor();
  for (const name of ["启动", "复制", "重命名", "删除"]) assert.equal(await work.getByRole("button", { name, exact: true }).count(), 1, name);
  assert.equal(await work.getByRole("button", { name: "停止", exact: true }).count(), 0);

  // An unfinished copy can only be deleted.
  const half = rows.nth(2);
  await half.getByText(/复制中/).waitFor();
  assert.equal(await half.locator("button").count(), 1);
  await half.getByRole("button", { name: "删除", exact: true }).waitFor();

  // Creating: a duplicate name is refused with the server's message.
  await panel.getByRole("textbox", { name: "实例名称" }).first().fill("工作");
  await panel.getByRole("button", { name: "新建实例" }).click();
  await panel.getByRole("alert").filter({ hasText: "已有名为“工作”的实例" }).waitFor();
  await panel.getByRole("textbox", { name: "实例名称" }).first().fill("个人");
  await panel.getByRole("button", { name: "新建实例" }).click();
  await panel.getByRole("status").filter({ hasText: "已创建实例“个人”" }).waitFor();
  await rows.nth(3).waitFor();
  assert.deepEqual(posts.at(-1), { action: "create", name: "个人" });
  await page.screenshot({ path: fileURLToPath(new URL("list.png", output)), fullPage: true });

  // Starting shows progress, and nothing else is offered meanwhile.
  await work.getByRole("button", { name: "启动", exact: true }).click();
  await work.getByText("正在启动…").waitFor();
  assert.equal(await work.getByRole("button", { name: "删除", exact: true }).count(), 0);
  assert.deepEqual(posts.at(-1), { action: "start", instance: "a1b2c3" });
  await page.screenshot({ path: fileURLToPath(new URL("starting.png", output)), fullPage: true });

  // A failure stays visible after the operation ends.
  instances[1].operation = { kind: "start", running: false, error: "exit status 1：代理没有配置" };
  await work.getByRole("alert").filter({ hasText: "操作失败：exit status 1：代理没有配置" }).waitFor({ timeout: 8000 });
  await work.getByRole("button", { name: "启动", exact: true }).waitFor();
  await page.screenshot({ path: fileURLToPath(new URL("failed.png", output)), fullPage: true });
  delete instances[1].operation;

  // Deleting needs the exact name.
  await work.getByRole("button", { name: "删除", exact: true }).click();
  const confirm = work.getByRole("button", { name: "确认删除", exact: true });
  await confirm.waitFor();
  assert.ok(await confirm.isDisabled());
  await work.getByRole("textbox", { name: "实例名称" }).fill("工");
  assert.ok(await confirm.isDisabled());
  await work.getByRole("textbox", { name: "实例名称" }).fill("工作");
  assert.ok(await confirm.isEnabled());
  await page.screenshot({ path: fileURLToPath(new URL("delete.png", output)), fullPage: true });
  await confirm.click();
  await page.waitForFunction(() => document.querySelectorAll(".instance-row").length === 3);
  assert.deepEqual(posts.at(-1), { action: "delete", instance: "a1b2c3", confirm_name: "工作" });

  // In an instance's own workbench, that instance cannot stop or delete itself.
  instances.push({ id: "999999", name: "自己", profile: "/h/.claude-cage/inst/999999", state: { service: true, vm: true }, proxy_port: 17903 });
  current = "999999";
  const own = panel.locator(".instance-row").filter({ hasText: "自己" });
  await own.getByText("当前", { exact: true }).waitFor({ timeout: 8000 });
  assert.equal(await own.getByRole("button", { name: "停止", exact: true }).count(), 0);
  assert.equal(await own.getByRole("button", { name: "删除", exact: true }).count(), 0);
  assert.equal(await own.getByRole("button", { name: "重命名", exact: true }).count(), 1);

  assert.deepEqual(errors, []);
  console.log("instances page ok");
} finally {
  await browser.close();
}
