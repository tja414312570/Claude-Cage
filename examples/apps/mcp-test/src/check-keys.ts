import { app } from "cage:app";
import { derive, testKeys, TESTED } from "./tester";

// 检测 Claude 账号 reads every saved account's Claude Session Key with the
// session key tester and writes what it learns back into the app's own store,
// so 账号管理 shows 注册时间、账号年龄、是否被禁用、是否需要 KYC 和当前套餐.

export default app(async ({ cage, log }: any) => {
  const accounts: any[] = (await cage.store.get("accounts")) || [];
  const withKey = accounts.filter((r: any) => r.claude_session_key);
  log.info(`账号 ${accounts.length} 条，其中 ${withKey.length} 条有 Claude Session Key`);

  for (const record of accounts) derive(record);

  if (!withKey.length) {
    for (const record of accounts) {
      for (const key of TESTED) delete record[key];
      record.check_state = "未检测";
      delete record.check_error;
      delete record.checked_at;
    }
    await cage.store.set("accounts", accounts);
    log.info("没有可检测的 Session Key，已写回账号的派生字段");
    return { accounts: accounts.length, tested: 0 };
  }

  const { tested, alive, summary } = await testKeys(cage, log, accounts);
  await cage.store.set("accounts", accounts);
  const line = summary
    ? `共 ${summary.total} 个，正常 ${summary.alive}，被禁用 ${summary.restricted}，密钥无效 ${summary.invalid}，失败 ${summary.error}`
    : `正常 ${alive} 个`;
  log.info(`检测完成：${line}`);
  return { accounts: accounts.length, tested, alive, summary };
});
