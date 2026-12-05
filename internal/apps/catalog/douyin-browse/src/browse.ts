import { app } from "cage:app";

type Inputs = {
  targets: "running" | "all" | string[];
  seconds: number;
  click: string;
  concurrency: number;
  close: boolean;
  useAI: boolean;
};

export default app(async ({ inputs, cage, log }: { inputs: Inputs; cage: any; log: any }) => {
  const list = await cage.instances.select(inputs.targets, { state: "running" });
  if (list.length === 0) cage.abort("没有运行中的实例：请先在实例管理里启动至少一个实例");
  log.info(`共 ${list.length} 个实例：${list.map((i: any) => i.name).join("、")}`);

  const results = await cage.parallel(list, inputs.concurrency, async (inst: any) => {
    const tab = await cage.step(`${inst.name}：打开抖音`, () => cage.browser(inst).open("https://www.douyin.com/"));
    try {
      await cage.step(`${inst.name}：等待页面`, () =>
        cage.retry(() => tab.waitFor({ text: "抖音", timeout: 30000 }), { times: 2, backoff: 2000 }));

      if (inputs.click) {
        await cage.step(`${inst.name}：点击“${inputs.click}”`, async () => {
          try {
            await tab.click({ text: inputs.click });
          } catch (e: any) {
            // Douyin changes its page often; a missing button is not fatal.
            log.warn(`${inst.name}：${e.message}`);
          }
        });
      }

      await cage.step(`${inst.name}：浏览 ${inputs.seconds} 秒`, () => cage.sleep(inputs.seconds * 1000, { jitter: 800 }));

      const page = await tab.snapshot();
      const shot = await tab.screenshot();
      await cage.artifact(`${inst.name}.jpg`, shot);

      let verdict: any = null;
      if (inputs.useAI) {
        verdict = await cage.step(`${inst.name}：AI 判断`, async () => {
          const r = await cage.ai.chat({
            json: true,
            messages: [
              { role: "system", content: '你会收到一个网页的标题和可见文字。判断它是否是抖音并在播放视频，猜测当前视频的标题。只输出 JSON：{"douyin":true/false,"playing":true/false,"title":"..."}' },
              { role: "user", content: `标题：${page.title}\n地址：${page.url}\n文字：${page.text.slice(0, 4000)}` },
            ],
          });
          return r.json ?? r.text;
        });
        log.info(`${inst.name}：AI 判断 ${JSON.stringify(verdict)}`);
      }
      log.info(`${inst.name}：完成，页面“${page.title}”`);
      return { title: page.title, url: page.url, verdict };
    } finally {
      if (inputs.close) await tab.close().catch(() => {});
    }
  });

  const ok = results.filter((r: any) => r.ok).length;
  log.info(`完成：${ok}/${results.length} 个实例成功`);
  return { ok, total: results.length, results: results.map((r: any) => ({ instance: r.item.name, ok: r.ok, error: r.error, ...r.value })) };
});
