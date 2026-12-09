import React, { useCallback, useEffect, useState } from "react";
import { ExternalLink, Minimize2 } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import { answerAppRun } from "./apps-api.mjs";
import { postInstances } from "./instances-api.mjs";
import { isDesktopHost } from "./runtime-env.mjs";
import {
  isModalMinimized,
  minimizeModal,
  pendingTrayEventName,
  restoreModal,
  syncMinimizedKeys,
} from "./pending-tray.mjs";
import { openAsyncUrlInNewTab } from "./window-open.mjs";
import {
  QuestionFieldsForm,
  QuestionMarkdown,
  buildInitialFieldValues,
  formatQuestionSubmission,
  validateRequiredFields,
} from "./apps-question-form.jsx";
import "./authz.css";

function isSafeHubRoute(path) {
  return (
    typeof path === "string"
    && (path.startsWith("/#") || path.startsWith("/api/apps/pages/"))
    && !path.startsWith("//")
    && !path.includes("..")
    && !path.includes("\\")
  );
}

export async function resolveQuestionActionUrl(action) {
  if (!action || typeof action !== "object") {
    throw new Error("无效的跳转动作");
  }
  if (action.kind === "open_instance_workbench") {
    if (!action.instance_id) {
      throw new Error("缺少目标实例 ID");
    }
    const reply = await postInstances({
      action: "open",
      instance: action.instance_id,
      ...(action.browser_view && { browser_view: true }),
      client_mode: "browser",
    });
    if (!reply?.url) {
      throw new Error("未获取到实例工作台地址");
    }
    return reply.url;
  }
  if (action.kind === "open_hub_route") {
    if (!isSafeHubRoute(action.path)) {
      throw new Error("不允许打开非同源路径");
    }
    return action.path;
  }
  throw new Error("不支持的跳转动作类型");
}

export async function openQuestionActionInNewTab(action) {
  return openAsyncUrlInNewTab(() => resolveQuestionActionUrl(action));
}

export function BrowserActionModal({ active = true, onAnswered }) {
  const tr = useTranslation();
  const desktopHost = isDesktopHost();
  const [runs, setRuns] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [text, setText] = useState("");
  const [fieldValues, setFieldValues] = useState({});
  const [blockedTarget, setBlockedTarget] = useState(null);
  const [, setTrayTick] = useState(0);

  useEffect(() => {
    const onTray = () => setTrayTick(n => n + 1);
    const ev = pendingTrayEventName();
    window.addEventListener(ev, onTray);
    return () => window.removeEventListener(ev, onTray);
  }, []);

  const pull = useCallback(async () => {
    try {
      const data = await hubApi("/apps/runs");
      setRuns(Array.isArray(data?.runs) ? data.runs : []);
    } catch {
      /* Hub reconnect handles session/connectivity recovery elsewhere. */
    }
  }, []);

  useEffect(() => {
    if (!active || desktopHost) return undefined;
    pull();
    const timer = setInterval(() => {
      if (!document.hidden) void pull();
    }, 1500);
    return () => clearInterval(timer);
  }, [active, desktopHost, pull]);

  const currentRun = !desktopHost
    ? runs.find(r => r.state === "running" && r.question?.action)
    : null;
  const question = currentRun?.question;
  const action = question?.action;
  const questionKey = currentRun && question ? `${currentRun.id}:${question.id || ""}` : "";

  useEffect(() => {
    setError("");
    setText("");
    setFieldValues(buildInitialFieldValues(question?.fields));
    setBlockedTarget(prev => (prev && prev.key === questionKey ? prev : null));
    syncMinimizedKeys("browser_action", questionKey ? [questionKey] : []);
  }, [questionKey]);

  if (!active || desktopHost || !currentRun || !question || !action || isModalMinimized("browser_action", questionKey)) {
    return null;
  }

  const openLabel = tr(action.open_label || "在新标签页打开");
  const cancelLabel = tr(action.cancel_label || "取消");
  const blockedUrl = blockedTarget?.key === questionKey ? blockedTarget.url : "";

  const fields = question.fields || [];
  const hasFields = fields.length > 0;

  const submitAnswer = async (value, { isTextSubmit = false } = {}) => {
    if (hasFields) {
      const lower = String(value || "").toLowerCase();
      const isAbort = lower === "canceled" || lower === "cancel" || lower === "skip" || lower === "abort" || lower === "pause";
      if (!isAbort) {
        const missing = validateRequiredFields(fields, fieldValues);
        if (missing.length > 0) {
          throw new Error(`${tr("请填写必填项")}: ${missing.join(", ")}`);
        }
      }
    }
    const payload = hasFields
      ? formatQuestionSubmission({
          option: isTextSubmit ? "" : value,
          fields,
          values: fieldValues,
          text: isTextSubmit ? value : text,
        })
      : value;
    await answerAppRun(currentRun.id, payload);
    setRuns(list => list.map(r => (r.id === currentRun.id ? { ...r, question: null } : r)));
    setBlockedTarget(null);
    restoreModal("browser_action", questionKey);
    onAnswered?.(currentRun, payload);
    void pull();
  };

  const extraOptions = Array.isArray(question.options)
    ? question.options.filter(o => o && o.value !== "opened" && o.value !== "canceled" && o.value !== "cancel")
    : [];

  const handleAnswerOption = async (value, opts) => {
    setBusy(true);
    setError("");
    try {
      await submitAnswer(value, opts);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  const handleOpen = async () => {
    setBusy(true);
    setError("");
    try {
      const result = await openQuestionActionInNewTab(action);
      if (result.blocked && result.url) {
        setBlockedTarget({ key: questionKey, url: result.url });
        setError(tr("浏览器阻止了自动打开新标签页，请点击下方链接手动打开。"));
        return;
      }
      if (!result.opened) {
        setError(tr("未能打开目标页面，请重试或取消。"));
        return;
      }
      await submitAnswer("opened");
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  const handleManualOpened = async () => {
    setBusy(true);
    setError("");
    try {
      await submitAnswer("opened");
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  const handleCancel = async () => {
    setBusy(true);
    setError("");
    try {
      await submitAnswer("canceled");
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="authz-approval-backdrop">
      <section className="authz-approval-dialog" role="dialog" aria-modal="true" aria-label={tr(question.title)}>
        <header className="authz-approval-header">
          <div className="authz-approval-title">
            <ExternalLink size={18} aria-hidden="true" />
            <h2>{tr(question.title)}</h2>
          </div>
          <div className="authz-approval-meta">
            {currentRun.app_title && <span className="hub-badge">{currentRun.app_title}</span>}
            <button
              type="button"
              className="quiet-button"
              disabled={busy}
              title={tr("最小化到状态栏")}
              onClick={() => minimizeModal("browser_action", questionKey, tr(question.title), currentRun.app_title ? `${currentRun.app_title} · ${tr(question.title)}` : tr(question.title))}
            >
              <Minimize2 size={14} aria-hidden="true" /> {tr("最小化")}
            </button>
          </div>
        </header>
        <div className="authz-approval-body">
          {question.message && (
            <p className="authz-approval-summary">{localizeBackendMessage(question.message, tr)}</p>
          )}
          {question.markdown && <QuestionMarkdown content={question.markdown} />}
          <QuestionFieldsForm
            questionId={question.id}
            fields={fields}
            values={fieldValues}
            onChange={setFieldValues}
            disabled={busy}
            tr={tr}
          />
          {question.text && (
            <div className="hub-field">
              <label htmlFor={`modal-answer-${question.id}`}>{tr("补充说明 / 追问指令")}</label>
              <input
                id={`modal-answer-${question.id}`}
                value={text}
                disabled={busy}
                onChange={e => setText(e.target.value)}
              />
            </div>
          )}
          {error && <p className="hub-error" role="alert">{error}</p>}
        </div>
        <footer className="authz-approval-actions">
          <div className="authz-approval-btn-row">
            <button type="button" className="quiet-button" disabled={busy} onClick={handleCancel}>
              {cancelLabel}
            </button>
            {question.text && (
              <button
                type="button"
                className="quiet-button"
                disabled={busy || !text.trim()}
                onClick={() => handleAnswerOption(text, { isTextSubmit: true })}
              >
                {tr("发送指令")}
              </button>
            )}
            {extraOptions.map(opt => (
              <button key={opt.value} type="button" className="quiet-button" disabled={busy} onClick={() => handleAnswerOption(opt.value)}>
                {tr(opt.label)}
              </button>
            ))}
            {blockedUrl ? (
              <a
                className="primary button-link"
                href={blockedUrl}
                target="_blank"
                rel="noopener noreferrer"
                onClick={handleManualOpened}
              >
                {openLabel}
              </a>
            ) : (
              <button type="button" className="primary" disabled={busy} onClick={handleOpen}>
                {openLabel}
              </button>
            )}
          </div>
        </footer>
      </section>
    </div>
  );
}
