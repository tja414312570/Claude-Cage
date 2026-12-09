---
title: 应用中心与自动化脚本
description: 使用 JavaScript / TypeScript 脚本在管理中心编排实例、控制浏览器、运行定时与事件触发自动化任务。
group: 日常工作
order: 10
keywords: 应用中心 app runner 脚本 自动化 菜单 授权 cage.* DeepSeek
---

# 应用中心：用脚本扩展管理中心

应用是用 JavaScript 或 TypeScript 写的脚本，在管理中心（`cage hub`）的“应用中心”里安装和运行。它可以找出运行中的实例，操作实例里的浏览器（打开网页、等待、点击、输入、截图），访问声明过的网站，调用 DeepSeek 等 AI 服务。

每次运行都是一个独立的 `cage app-runner` 进程，脚本运行在内置的 JS 引擎里（goja，TypeScript 由 esbuild 编译），没有 Node.js 的 `fs`、`child_process` 或网络。脚本只能通过 `cage.*` 调用 Cage，每次调用都由管理中心按应用声明并经你确认的权限检查。

## 目录

```
my-app/
├── app.json        清单
└── src/main.ts     脚本，可以 import 同目录里的其他文件
```

## 清单 `app.json`

```json
{
  "name": "douyin-browse",
  "displayName": "抖音浏览",
  "version": "0.1.0",
  "description": "在运行中的实例里打开抖音网页版并截图。",
  "permissions": ["instances.read", "browser.control", "ai"],
  "network": [],
  "contributes": {
    "actions": [{
      "id": "browse", "title": "浏览抖音", "script": "src/browse.ts", "timeout_seconds": 900,
      "inputs": [
        { "id": "targets", "title": "目标实例", "type": "instances", "default": "running" },
        { "id": "seconds", "title": "停留秒数", "type": "number", "default": 5, "minimum": 1, "maximum": 600 }
      ]
    }],
    "settings": [{ "id": "token", "title": "接口令牌", "type": "secret" }]
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `name` | 小写字母、数字和连字符，最多 40 个字符 |
| `permissions` | `instances.read`（读取实例）、`instances.manage`（启动、停止实例）、`browser.control`（控制实例浏览器）、`network`（访问 `network` 里的网站）、`ai`（调用 AI 服务）。没有就写 `[]` |
| `network` | `http.fetch` 能访问的主机，如 `api.example.com`、`*.example.com`。需要 `network` 权限。本机和内网地址一律拒绝 |
| `actions[].inputs` | 运行前的表单。`type`：`string`、`text`、`number`、`integer`、`boolean`、`choice`（配 `choices`）、`instances`（值为 `"running"`、`"all"` 或实例 id 列表） |
| `actions[].timeout_seconds` | 运行上限，默认 30 分钟，最多 24 小时 |
| `contributes.settings` | 用户填写一次的设置。`string` 可用 `cage.settings.get` 读取；`secret` 脚本读不到，只能写在 `http.fetch` 的请求头或请求内容里：`{{secret:token}}` |

清单不接受未知字段。应用更新后如果要了更多权限或网站，原来的确认失效，需要重新确认。

## 应用菜单

应用可以在清单里用 `contributes.menus` 向管理中心的左侧导航注册菜单。这是声明式 API：应用启用时注册，禁用或移除时注销，不需要常驻进程。用“从文件夹加载（热加载）”的应用修改 `app.json` 后，管理中心会在数秒内重新读取；禁用应用时，已经打开的菜单页也会退回应用中心。

```json
{
  "contributes": {
    "menus": [{
      "id": "accounts",
      "title": "账号管理",
      "icon": "users",
      "view": {
        "type": "records",
        "store": "accounts",
        "sort": { "key": "created", "order": "desc" },
        "empty": "还没有保存任何账号。",
        "columns": [
          { "key": "username", "title": "用户名", "suffix": "@proton.me" },
          { "key": "password", "title": "密码", "secret": true },
          { "key": "created", "title": "保存时间", "kind": "datetime" }
        ]
      }
    }]
  }
}
```

菜单的 `view.store` 对应 `cage.store` 里的一个键，值应为对象数组：

```js
await cage.store.set("accounts", [
  { username: "alice", password: "本地保存的密码", created: new Date().toISOString() },
]);
```

`view.columns` 是应用主动公开给菜单的字段白名单；对象里没有声明的字段不会出现在菜单数据里。`secret: true` 的列在界面中默认显示为圆点，点眼睛后才能查看；它只是显示保护，数据和保险箱一样保存在本机，并不是加密或访问控制。`kind` 可用 `text`、`datetime`、`bool`、`url`，`suffix` 会追加到显示值后面。

`hidden: true` 的列不显示在表格里，但仍会随记录返回，并在“查看”弹窗里按它的 `title`、`kind` 和 `secret` 显示；表格至少要留一列不隐藏。`view.detail: true` 让记录带上对象里的全部字段，没有声明的字段在弹窗里以字段名显示。菜单页每行都有“查看”按钮，弹窗列出这条记录的所有字段。

`view.refresh` 声明一个让记录保持最新的操作：

```json
"refresh": { "action": "check-keys", "max_age_seconds": 300 }
```

打开菜单时，如果距离上次刷新超过 `max_age_seconds`（或管理中心刚启动），管理中心会运行这个操作并返回 `refreshing`（运行 id）；窗口在刷新期间自动重读，直到运行结束。`max_age_seconds` 为 0 表示每次读取都刷新。刷新失败时返回 `refresh_error`，上一次成功的记录保持不变。刷新运行期间不能从菜单页修改记录。

每个启用应用最多声明 5 个菜单，每个菜单最多 30 列；`icon` 可用 `users`、`key`、`database`、`table`、`mail`、`shield`。菜单页读写应用自己的 `store`，不会执行应用代码。管理中心也提供同一份数据的已认证接口：

```text
GET  /api/apps/menus
GET  /api/apps/menus/{app}/{menu}
POST /api/apps/menus/{app}/{menu}
```

第一个接口返回当前启用应用的菜单列表和 revision；第二个接口返回菜单定义、按列裁剪后的记录（`view.detail` 时为整条记录）、每条记录在存储数组里的下标 `indexes`，以及这次读取的 `revision`；菜单声明了 `view.refresh` 时还会带上 `refreshing` 或 `refresh_error`。

第三个接口新增、修改或删除一条记录：

```json
{ "action": "update", "index": 0, "revision": "9f2c…", "values": { "nickname": "Leo" } }
```

- `action` 是 `insert`、`update` 或 `delete`；`index` 是 `indexes` 里给出的下标，新增时不需要。
- `values` 只能包含菜单声明的列，`null` 或空字符串表示清空这一列；密文列以明文写入。
- 未声明的字段和存储里的其它键保持不变；`revision` 与读取时不一致会返回 409，需要重新读取。
- 应用有运行中的任务时写入会被拒绝：运行会整份重写存储，可能覆盖这次修改。

未启用、已移除或 manifest 无效的应用不会注册菜单，也不能读写菜单数据。

## 脚本

```ts
import { app } from "cage:app";

export default app(async ({ inputs, cage, log }) => {
  const list = await cage.instances.select(inputs.targets);      // 默认只取运行中的实例
  const results = await cage.parallel(list, 3, async inst => {    // 最多同时 3 个
    const tab = await cage.step(`${inst.name} 打开`, () => cage.browser(inst).open("https://www.douyin.com/"));
    await tab.waitFor({ text: "推荐", timeout: 20000 });
    await tab.click("推荐");
    await cage.sleep(inputs.seconds * 1000, { jitter: 1000 });
    await cage.artifact(`${inst.name}.jpg`, await tab.screenshot());
    await tab.close();
  });
  return { ok: results.filter(r => r.ok).length };
});
```

| 接口 | 说明 |
| --- | --- |
| `cage.instances.list({state, proxy, name})` / `select(selector, filter)` / `get(inst)` | 实例：`{id, name, proxy, proxy_name, state, running}` |
| `cage.instances.start(inst)` / `stop(inst)` / `ensureRunning(inst)` | 需要 `instances.manage` |
| `cage.browser(inst).open(url)` / `tabs()` / `active()` / `tab(id)` | 返回标签页对象 |
| `tab.waitFor({text, url, timeout})` | 等页面出现文字或地址，超时报错 |
| `tab.click("文字")` / `click({x, y})` / `click({index})` | 按可点击元素的文字、坐标或序号点击 |
| `tab.type(text)` / `key("Enter", ["ctrl"])` / `scroll(dy)` | 输入、按键、滚动 |
| `tab.snapshot()` / `screenshot()` | 页面文字和可点击元素；截图 `{mime, data}` |
| `tab.navigate(url)` / `reload()` / `back()` / `forward()` / `close()` | |
| `cage.http.fetch(url, {method, headers, body})` | 返回 `{status, ok, headers, text, json()}`，最多 5 MB |
| `cage.ai.chat({provider, model, messages, json})` | 返回 `{text, json, usage}`。服务在“应用中心 → AI 服务”配置，脚本拿不到 API Key |
| `cage.parallel(list, n, fn)` | 并发执行；单个失败记入结果，其他继续 |
| `cage.retry(fn, {times, backoff})` / `cage.step(name, fn)` / `cage.sleep(ms, {jitter})` / `cage.abort(reason)` | 重试、运行记录里的步骤、等待、中止 |
| `cage.artifact(name, data)` | 保存截图、文字或 JSON，显示在运行记录里 |
| `cage.store.get/set/delete(key)` / `cage.settings.get(id)` | 应用自己的存储（最多 1 MB）；普通设置 |
| `log.info/warn/error(...)`、`console.log` | 运行日志 |

同一时刻一个实例的浏览器只归一个运行控制，另一个运行使用它会直接报错，不会互相等待。

每次运行的日志会写入磁盘，单个运行的日志文件上限为 64 MB；达到上限后运行继续，但后续日志不再保存，界面会显示提示。

## 安装与调试

- 管理中心 → 应用中心 → 离线市场：随 Cage 提供的应用，安装不联网。
- “从文件安装”：zip 包，`app.json` 在顶层或唯一的顶层目录里，最多 20 MB、500 个文件，不能有链接。文件名必须能在 Windows 上创建，不能仅大小写不同，也不能使用 `CON`、`NUL` 等保留名称。安装前会编译所有脚本。
- 命令行：`cage app list`；`cage app run <应用名或目录> --input 'targets=["cage-01"]' --input seconds=5`。直接运行目录便于开发，日志实时打印，截图保存在 `<数据目录>/apps/runs/<运行>/artifacts/`。

## 不提供

保险箱、Cage 账户、手机配对、删除实例、在网页里执行任意 JavaScript 都不开放给应用。菜单目前只有记录视图（可以在管理中心里新增、修改和删除记录）；自定义执行页面、插槽、定时和事件触发将在后续版本加入。
