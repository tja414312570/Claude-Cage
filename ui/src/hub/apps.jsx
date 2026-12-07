import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { addBackgroundRun } from "./app-background.mjs";
import { usePageShown } from "./page-cache.mjs";
import {
  TABS,
  cancelAppRun,
  fetchAppRevision,
  fetchAppZipArchive,
  fetchAppsOverview,
  nativeBridge,
  normalizeAppsTab,
  openAppPage,
  openAppWindow,
  postAppAction,
  startAppRun,
  uploadZip,
} from "./apps-api.mjs";
import {
  AppDetailModal,
  ConfirmModal,
  InputField,
  LinkDirectoryModal,
  PermissionManagerModal,
  RunForm,
  RunModal,
  ScopeModal,
  SettingsModal,
} from "./apps-forms.jsx";
import { CatalogAppsList, InstalledAppsList, OpsTab, ProvidersTab, RunDetail } from "./apps-list.jsx";
import "./apps.css";

export { InputField, RunDetail, openAppPage, openAppWindow };

export function AppWindowPage({ name, actionId, runId: givenRun = "" }) {
  const tr = useTranslation();
  const [app, setApp] = useState(null), [error, setError] = useState(""), [ownRun, setOwnRun] = useState("");
  const [generation, setGeneration] = useState(0), [notice, setNotice] = useState("");
  const [closeAsk, setCloseAsk] = useState(false);
  const runRef = useRef("");
  const latestRun = useRef(null);
  const noteRun = useCallback(run => { latestRun.current = run; }, []);
  useEffect(() => { runRef.current = ownRun; }, [ownRun]);
  useEffect(() => {
    fetchAppsOverview().then(d => {
      const found = d.apps.find(a => a.name === name);
      if (!found) throw new Error(tr("没有安装这个应用。"));
      setApp(found);
    }).catch(e => setError(e.message));
  }, [name, tr, generation]);
  useEffect(() => {
    if (givenRun) return;
    let live = true, timer, revision = null;
    const poll = async () => {
      try {
        const r = await fetchAppRevision(name);
        if (revision !== null && r.revision !== revision) {
          const running = runRef.current;
          if (running) await cancelAppRun(running).catch(() => {});
          setNotice(tr("代码已更新，已重新加载。"));
          setGeneration(g => g + 1);
        }
        revision = r.revision;
      } catch {
      }
      if (live) timer = setTimeout(poll, 1000);
    };
    poll();
    return () => { live = false; clearTimeout(timer); };
  }, [name, tr, givenRun]);
  const action = app?.actions.find(a => a.id === actionId) || app?.actions[0];
  const ready = app && action && app.granted && app.enabled;
  const noForm = ready && !(action.inputs || []).length;
  const start = useCallback(async () => {
    setError("");
    try { setOwnRun((await startAppRun(app.name, action.id, {})).id); }
    catch (e) { setError(e.message); }
  }, [app, action]);
  const started = useRef(-1);
  useEffect(() => {
    if (givenRun) return;
    if (noForm && started.current !== generation) { started.current = generation; start(); }
    else if (!noForm && generation > 0) setOwnRun("");
  }, [noForm, start, generation, givenRun]);
  useEffect(() => { if (app) document.title = app.title; }, [app]);
  const forceClose = useCallback(() => {
    const bridge = nativeBridge();
    if (window.chrome?.webview) window.chrome.webview.postMessage({ action: "closeAppWindow" });
    else if (bridge) bridge.postMessage({ action: "closeAppWindow" }).catch(() => window.close());
    else window.close();
  }, []);
  useEffect(() => {
    window.__cageCloseRequested = () => {
      if (latestRun.current?.state === "running") setCloseAsk(true);
      else forceClose();
      return true;
    };
    return () => { delete window.__cageCloseRequested; };
  }, [forceClose]);
  const closeToBackground = () => {
    const run = latestRun.current;
    if (run && app) addBackgroundRun({ app: name, action: actionId, runId: run.id, title: app.title, actionTitle: action?.title || "", window: action?.window || null });
    setCloseAsk(false);
    forceClose();
  };
  const closeAndCancel = async () => {
    const run = latestRun.current;
    if (run) await cancelAppRun(run.id).catch(() => {});
    setCloseAsk(false);
    forceClose();
  };
  if (error) return <main className="app-window"><p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p></main>;
  if (!app) return <main className="app-window"><p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p></main>;
  return (
    <main className="app-window">
      <header className="app-window-head">
        {app.icon_url && <img className="app-window-icon" src={app.icon_url} alt="" />}
        <strong>{app.title}</strong>
        <span className="hub-meta-inline">{app.version}</span>
        {app.linked && <span className="hub-badge ok" title={app.linked}>{tr("热加载")}</span>}
      </header>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {!ready
        ? <p className="hub-warning">{tr("请先在管理中心的应用中心里确认权限并启用这个应用。")}</p>
        : givenRun
          ? <RunDetail key={givenRun} id={givenRun} onState={noteRun} />
          : ownRun
            ? <RunDetail key={ownRun} id={ownRun} onBack={noForm ? start : () => setOwnRun("")} backLabel={tr("再次运行")} onState={noteRun} />
            : noForm
              ? <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>
              : <RunForm app={{ ...app, actions: [action] }} onStarted={run => setOwnRun(run.id)} onCancel={forceClose} />}
      {closeAsk && (
        <div className="app-window-close">
          <section className="app-panel" role="dialog" aria-modal="true" aria-label={tr("关闭窗口")}>
            <strong>{tr("任务还在运行")}</strong>
            <p className="field-help">{tr("关闭窗口后，任务可以继续在后台运行，也可以结束它。")}</p>
            <div className="hub-actions">
              <button className="primary" onClick={closeToBackground}>{tr("后台运行")}</button>
              <button className="quiet-button" onClick={closeAndCancel}>{tr("结束任务")}</button>
              <button className="quiet-button" onClick={() => setCloseAsk(false)}>{tr("取消")}</button>
            </div>
          </section>
        </div>
      )}
    </main>
  );
}

export function AppsPage({ initialTab, active = true }) {
  const tr = useTranslation();
  const [tab, setTab] = useState(() => normalizeAppsTab(initialTab));
  const [opsSubtab, setOpsSubtab] = useState(() => (initialTab === "runs" ? "runs" : "automation"));
  const [data, setData] = useState(null), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [panel, setPanel] = useState(null);
  const [confirmRemoveApp, setConfirmRemoveApp] = useState(null);
  const [runId, setRunId] = useState("");
  const [busy, setBusy] = useState("");
  const [linking, setLinking] = useState(null);
  const [linkError, setLinkError] = useState("");
  const [appQuery, setAppQuery] = useState("");
  const [appFilter, setAppFilter] = useState("all");
  const [catQuery, setCatQuery] = useState("");
  const fileInput = useRef(null);
  const bridge = nativeBridge();

  useEffect(() => {
    setTab(normalizeAppsTab(initialTab));
    if (initialTab === "runs") setOpsSubtab("runs");
    else if (initialTab === "automation") setOpsSubtab("automation");
    setRunId("");
    setPanel(null);
    setNotice("");
    setError("");
  }, [initialTab]);

  const load = useCallback(async () => {
    try {
      setData(await fetchAppsOverview());
      setError("");
      window.dispatchEvent(new Event("cage-app-menus-change"));
    } catch (e) {
      setError(e.message);
    }
  }, []);
  useEffect(() => { load(); }, [load]);
  usePageShown(active, load);

  const go = next => {
    setTab(next);
    setRunId("");
    setPanel(null);
    setNotice("");
    setError("");
    setConfirmRemoveApp(null);
    history.pushState(null, "", `#apps/${next}`);
  };

  const act = async (name, action, label) => {
    setBusy(name + action);
    setError("");
    setNotice("");
    try {
      const app = await postAppAction({ action, name });
      await load();
      if (action === "install") {
        setTab("installed");
        setPanel(app.granted ? null : { kind: "permissions", name });
      }
      if (action === "remove") setConfirmRemoveApp(null);
      if (label) setNotice(label);
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };

  const upload = async file => {
    if (!file) return;
    setBusy("upload");
    setError("");
    try {
      const app = await uploadZip(file);
      await load();
      setTab("installed");
      setPanel(app.granted ? null : { kind: "permissions", name: app.name });
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
      if (fileInput.current) fileInput.current.value = "";
    }
  };

  const exportApp = async app => {
    setBusy(`${app.name}:export`);
    setError("");
    setNotice("");
    try {
      const resp = await fetchAppZipArchive(app.name);
      if (!resp.ok) {
        const text = await resp.text();
        let msg = text;
        try { msg = JSON.parse(text)?.message || JSON.parse(text)?.error || text; } catch {}
        throw new Error(msg || tr("导出失败"));
      }
      const disp = resp.headers.get("Content-Disposition") || "";
      const match = disp.match(/filename="?([^"]+)"?/i);
      const filename = match?.[1] || `${app.name}-${app.version || "app"}.zip`;
      if (bridge) {
        const bytes = new Uint8Array(await resp.arrayBuffer());
        let binary = "";
        const chunk = 0x8000;
        for (let i = 0; i < bytes.length; i += chunk) {
          binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
        }
        const res = await bridge.postMessage({ action: "saveZipFile", filename, dataBase64: btoa(binary) });
        if (res?.saved) setNotice(tr("已导出 {0}", filename));
      } else {
        const blob = await resp.blob();
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
        setNotice(tr("已开始导出 {0}", filename));
      }
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };

  const pickLinkDir = async () => {
    if (!bridge) return;
    try {
      const res = await bridge.postMessage({ action: "pickDirectory" });
      if (res && !res.canceled && res.path) setLinking(res.path);
    } catch (e) {
      setLinkError(localizeBackendMessage(e.message, tr));
    }
  };

  const openRun = id => {
    setTab("ops");
    setOpsSubtab("runs");
    setRunId(id);
    setPanel(null);
    setNotice("");
    setError("");
  };

  const openTargetEntry = (app, entry, fallbackPanel) => {
    setError("");
    if (entry?.page) {
      openAppPage(app, entry).catch(e => setError(localizeBackendMessage(e.message, tr)));
      return;
    }
    if (entry?.action) {
      const target = app.actions.find(a => a.id === entry.action);
      if (target?.window) {
        openAppWindow(app, target).catch(e => setError(localizeBackendMessage(e.message, tr)));
        return;
      }
      if (target) {
        setPanel({ kind: "run", name: app.name, actions: [target] });
        return;
      }
    }
    fallbackPanel();
  };

  const handlePrimaryRun = app => openTargetEntry(app, app.entries?.launch, () => {
    if (app.actions.length === 1 && app.actions[0].window) {
      openAppWindow(app, app.actions[0]).catch(e => setError(localizeBackendMessage(e.message, tr)));
      return;
    }
    setPanel({ kind: "run", name: app.name });
  });

  const openSettings = app => openTargetEntry(app, app.entries?.settings, () => {
    setPanel({ kind: "settings", name: app.name });
  });

  const linkDirectory = async event => {
    event.preventDefault();
    setBusy("link");
    setLinkError("");
    try {
      const app = await postAppAction({ action: "link", path: linking.trim() });
      await load();
      setLinking(null);
      setPanel(app.granted ? null : { kind: "permissions", name: app.name });
    } catch (err) {
      setLinkError(localizeBackendMessage(err.message, tr));
    } finally {
      setBusy("");
    }
  };

  const apps = useMemo(() => data?.apps || [], [data]);
  const panelApp = panel && apps.find(a => a.name === panel.name);

  const filteredApps = useMemo(() => {
    const needle = appQuery.trim().toLowerCase();
    return apps.filter(app => {
      if (appFilter === "enabled" && (!app.granted || !app.enabled)) return false;
      if (appFilter === "disabled" && (!app.granted || app.enabled)) return false;
      if (appFilter === "pending" && app.granted) return false;
      if (appFilter === "launch" && !app.has_launch) return false;
      if (appFilter === "instance" && !app.has_instance) return false;
      if (appFilter === "triggers" && !app.has_triggers) return false;
      if (!needle) return true;
      return `${app.title} ${app.name} ${app.description || ""}`.toLowerCase().includes(needle);
    });
  }, [apps, appFilter, appQuery]);

  const filteredCatalog = useMemo(() => {
    const list = data?.catalog || [];
    const needle = catQuery.trim().toLowerCase();
    if (!needle) return list;
    return list.filter(c => `${c.title} ${c.name} ${c.description || ""}`.toLowerCase().includes(needle));
  }, [data, catQuery]);

  return (
    <div className="hub-panel">
      <div role="tablist" aria-label={tr("应用中心")} className="hub-tabs">
        {TABS.map(([id, label]) => <button key={id} role="tab" aria-selected={tab === id} onClick={() => go(id)}>{tr(label)}</button>)}
      </div>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      {tab === "installed" && (
        <>
          <InstalledAppsList
            data={data}
            error={error}
            apps={apps}
            filteredApps={filteredApps}
            appQuery={appQuery}
            setAppQuery={setAppQuery}
            appFilter={appFilter}
            setAppFilter={setAppFilter}
            fileInput={fileInput}
            upload={upload}
            busy={busy}
            openLinkModal={() => { setLinkError(""); setLinking(""); }}
            load={load}
            bridge={bridge}
            active={active && tab === "installed"}
            handlePrimaryRun={handlePrimaryRun}
            setPanel={setPanel}
            setError={setError}
            exportApp={exportApp}
            openSettings={openSettings}
            act={act}
            setConfirmRemoveApp={setConfirmRemoveApp}
          />

          {linking !== null && (
            <LinkDirectoryModal
              linking={linking}
              setLinking={setLinking}
              linkError={linkError}
              busy={busy === "link"}
              bridge={bridge}
              pickLinkDir={pickLinkDir}
              onSubmit={linkDirectory}
              onClose={() => { setLinking(null); setLinkError(""); }}
            />
          )}

          {confirmRemoveApp && (
            <ConfirmModal
              title={tr("删除")}
              message={tr("删除应用“{0}”？它的设置和存储会一并删除，运行记录保留。", confirmRemoveApp.title)}
              busy={!!busy}
              onConfirm={() => act(confirmRemoveApp.name, "remove", tr("已删除。"))}
              onCancel={() => setConfirmRemoveApp(null)}
            />
          )}

          {panelApp && panel.kind === "detail" && (
            <AppDetailModal
              app={panelApp}
              onClose={() => setPanel(null)}
              onManagePermissions={() => setPanel({ kind: "permissions", name: panelApp.name })}
              onOpenSettings={() => {
                setPanel(null);
                openSettings(panelApp);
              }}
              onManageScope={() => setPanel({ kind: "scope", name: panelApp.name })}
            />
          )}
          {panelApp && panel.kind === "permissions" && (
            <PermissionManagerModal app={panelApp} onCancel={() => setPanel(null)} onDone={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />
          )}
          {panelApp && panel.kind === "scope" && (
            <ScopeModal app={panelApp} onCancel={() => setPanel(null)} onDone={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />
          )}
          {panelApp && panel.kind === "run" && (
            <RunModal app={panelApp} actions={panel.actions || null} onCancel={() => setPanel(null)} onStarted={run => { setPanel(null); openRun(run.id); }} onOpenWindow={openAppWindow} />
          )}
          {panelApp && panel.kind === "settings" && (
            <SettingsModal app={panelApp} onCancel={() => setPanel(null)} onSaved={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />
          )}
        </>
      )}

      {tab === "catalog" && (
        <CatalogAppsList
          data={data}
          error={error}
          filteredCatalog={filteredCatalog}
          catQuery={catQuery}
          setCatQuery={setCatQuery}
          busy={busy}
          act={act}
        />
      )}

      {tab === "ops" && (
        <OpsTab
          apps={apps}
          subtab={opsSubtab}
          onSubtabChange={next => {
            setOpsSubtab(next);
            setRunId("");
          }}
          runId={runId}
          setRunId={setRunId}
          openRun={openRun}
        />
      )}
      {tab === "ai" && <ProvidersTab />}
    </div>
  );
}
