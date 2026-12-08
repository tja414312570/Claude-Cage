import { app } from "cage:app";
import { derive, testKeys, TESTED } from "./tester";

// 检测 Claude 账号 reads every saved account's Claude Session Key with the
// session key tester and writes what it learns back into the app's own store,
// so 账号管理 shows 注册时间、账号年龄、是否被禁用、是否需要 KYC 和当前套餐.

export default app(async ({ inputs, cage, log }: any) => {
  const accounts: any[] = (await cage.store.get("accounts")) || [];
  const onlyUnchecked = Boolean(inputs?.only_unchecked);
  const userFilter = new Set(
    Array.isArray(inputs?.usernames)
      ? inputs.usernames.map((u: any) => String(u || "").trim().toLowerCase()).filter(Boolean)
      : [],
  );

  for (const record of accounts) derive(record);

  const targets = accounts.filter((r: any) => {
    if (!r?.claude_session_key) return false;
    if (userFilter.size > 0 && !userFilter.has(String(r.username || "").trim().toLowerCase())) return false;
    if (onlyUnchecked) {
      return !r.checked_at || !r.check_state || r.check_state === "未检测" || r.check_state === "检测失败";
    }
    return true;
  });

  log.info(
    `账号 ${accounts.length} 条，本次筛选待检测 ${targets.length} 条${onlyUnchecked ? "（仅未检测/失败）" : ""}${userFilter.size ? `（指定 ${userFilter.size} 个账号）` : ""}`,
  );

  if (!targets.length) {
    for (const record of accounts) {
      if (!record.claude_session_key) {
        for (const key of TESTED) delete record[key];
        if (!record.check_state) record.check_state = "未检测";
        delete record.check_error;
        delete record.checked_at;
      }
    }
    await cage.store.set("accounts", accounts);
    log.info("没有需要检测的 Session Key，已写回账号的派生字段");
    return { accounts: accounts.length, tested: 0, alive: 0 };
  }

  const { tested, alive, summary } = await testKeys(cage, log, targets);
  await cage.store.set("accounts", accounts);
  const line = summary
    ? `共 ${summary.total} 个，正常 ${summary.alive}，被禁用 ${summary.restricted}，密钥无效 ${summary.invalid}，失败 ${summary.error}`
    : `正常 ${alive} 个`;
  log.info(`检测完成：${line}`);
  return { accounts: accounts.length, tested, alive, summary };
});
