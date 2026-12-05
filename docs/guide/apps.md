# 应用中心：用脚本扩展全局管理

应用是用 JavaScript 或 TypeScript 写的脚本，在全局管理（`cage hub`）的“应用中心”里安装和运行。它可以找出运行中的实例，操作实例里的浏览器（打开网页、等待、点击、输入、截图），访问声明过的网站，调用 DeepSeek 等 AI 服务。

每次运行都是一个独立的 `cage app-runner` 进程，脚本运行在内置的 JS 引擎里（goja，TypeScript 由 esbuild 编译），没有 Node.js 的 `fs`、`child_process` 或网络。脚本只能通过 `cage.*` 调用 Cage，每次调用都由全局管理按应用声明并经你确认的权限检查。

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
| `contributes.settings` | 用户填写一次的设置。`string` 可用 `cage.settings.get` 读取；`secret` 脚本读不到，只能写在 `http.fetch` 请求头里：`{{secret:token}}` |

清单不接受未知字段。应用更新后如果要了更多权限或网站，原来的确认失效，需要重新确认。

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

- 全局管理 → 应用中心 → 离线市场：随 Cage 提供的应用，安装不联网。
- “从文件安装”：zip 包，`app.json` 在顶层或唯一的顶层目录里，最多 20 MB、500 个文件，不能有链接。文件名必须能在 Windows 上创建，不能仅大小写不同，也不能使用 `CON`、`NUL` 等保留名称。安装前会编译所有脚本。
- 命令行：`cage app list`；`cage app run <应用名或目录> --input 'targets=["cage-01"]' --input seconds=5`。直接运行目录便于开发，日志实时打印，截图保存在 `<数据目录>/apps/runs/<运行>/artifacts/`。

## 不提供

保险箱、Cage 账户、手机配对、删除实例、在网页里执行任意 JavaScript 都不开放给应用。菜单、自定义页面、插槽、定时和事件触发将在后续版本加入。
