import React, { useState } from "react";
import { languages, useTranslation } from "../interface-language.mjs";
import { hubApi } from "./api.mjs";

export function SystemPage({ hub, onLanguage }) {
  const tr = useTranslation();
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const choose = async language => {
    setSaving(true);
    setError("");
    try {
      await onLanguage(await hubApi("/hub/language", { language }));
    } catch (e) {
      setError(e.message);
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="hub-panel">
      <section className="hub-section">
        <h2>{tr("界面语言")}</h2>
        <label className="hub-field">
          <span>{tr("界面语言")}</span>
          <select value={hub.language} disabled={saving} onChange={e => choose(e.target.value)}>
            <option value="system">{tr("跟随系统")}</option>
            {languages.map(l => <option key={l.id} value={l.id}>{l.name}</option>)}
          </select>
        </label>
        <p className="field-help">{tr("全局管理与 Cage 桌面应用使用同一个界面语言设置。")}</p>
        {error && <p className="hub-error" role="alert">{error}</p>}
      </section>
      <section className="hub-section">
        <h2>{tr("关于")}</h2>
        <dl className="hub-facts">
          <dt>{tr("版本")}</dt><dd>{hub.version}</dd>
          <dt>{tr("数据目录")}</dt><dd><code>{hub.root}</code></dd>
          <dt>{tr("系统")}</dt><dd>{hub.platform}</dd>
        </dl>
        <p className="field-help">{tr("每个实例的虚拟机、指纹和登录状态互相独立；所有实例共用代理管理中的节点库和代理核心。")}</p>
      </section>
    </div>
  );
}
