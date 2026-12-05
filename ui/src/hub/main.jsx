import React, { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { Activity, Blocks, KeyRound, Layers, Mail, Network, Settings } from "lucide-react";
import { applyInterfaceLanguage, prepareInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { hubApi, openSession } from "./api.mjs";
import { InstancesPage } from "./instances";
import { InstanceSettingsPage } from "./instance-settings";
import { ProxiesPage } from "./proxies";
import { SystemPage } from "./system";
import { VaultPage } from "./vault";
import { MailPage } from "./mail";
import { BaseSetup } from "./base-setup";
import { OperationsPage } from "./operations";
import { AppsPage } from "./apps";
import { HubStatusBar } from "./status-bar";
import { baseSetupVisible } from "./setup-state";
import logo from "../logo.png";
import "../style.css";
import "./hub.css";

const pages = [
  { id: "instances", icon: Layers },
  { id: "mail", icon: Mail },
  { id: "apps", icon: Blocks },
  { id: "operations", icon: Activity },
  { id: "proxies", icon: Network },
  { id: "vault", icon: KeyRound },
  { id: "system", icon: Settings },
];
const validPages = new Set(pages.map(page => page.id));

function routeFromLocation() {
  const parts = location.hash.slice(1).split("/");
  return {
    page: validPages.has(parts[0]) ? parts[0] : "instances",
    subpage: parts[1] || "",
  };
}

function Hub() {
  const tr = useTranslation();
  const labels = { instances: tr("实例管理"), mail: tr("邮箱管理"), apps: tr("应用中心"), operations: tr("操作"), proxies: tr("代理管理"), vault: tr("密码保险箱"), system: tr("系统设置") };
  const initialHash = location.hash.slice(1).split("/");
  const settingsInstance = initialHash[0] === "instance-settings" ? decodeURIComponent(initialHash[1] || "") : "";
  const [state, setState] = useState({ ready: false, error: "" });
  const [page, setPage] = useState(() => (pages.some(p => p.id === initialHash[0]) ? initialHash[0] : "instances"));
  const [subpage, setSubpage] = useState(() => initialHash[1] || "");
  const [hub, setHub] = useState(null);
  const [later, setLater] = useState(() => sessionStorage.getItem("cage-hub-setup-later") === "1");
  const [forceSetup, setForceSetup] = useState(false);
  const navigate = (nextPage, nextSubpage = "") => {
    setPage(nextPage);
    setSubpage(nextSubpage);
    history.pushState(null, "", `#${nextPage}${nextSubpage ? `/${nextSubpage}` : ""}`);
  };

  const applyLanguage = async info => {
    const catalog = await prepareInterfaceLanguage(info.active_language);
    await applyInterfaceLanguage({ language: info.language, active: info.active_language }, catalog);
  };

  useEffect(() => {
    (async () => {
      try {
        await openSession();
        const info = await hubApi("/hub");
        await applyLanguage(info).catch(() => {});
        setHub(info);
        setState({ ready: true, error: "" });
      } catch (e) {
        setState({ ready: false, error: e.message });
      }
    })();
  }, []);

  useEffect(() => {
    document.title = tr("Cage 全局管理");
  });
  useEffect(() => {
    const sync = () => {
      const route = routeFromLocation();
      setPage(route.page);
      setSubpage(route.subpage);
    };
    window.addEventListener("popstate", sync);
    window.addEventListener("hashchange", sync);
    return () => {
      window.removeEventListener("popstate", sync);
      window.removeEventListener("hashchange", sync);
    };
  }, []);

  if (!state.ready) {
    return (
      <main className="hub-start" role={state.error ? "alert" : "status"}>
        <img src={logo} alt="" width="56" height="56" />
        <p>{state.error || tr("正在打开全局管理…")}</p>
      </main>
    );
  }
  if (settingsInstance) return <InstanceSettingsPage id={settingsInstance} />;
  // Then the base environment every instance is copied from.
  if (baseSetupVisible(hub, later, forceSetup)) {
    return <BaseSetup
      storageRoot={hub.root}
      onDone={async () => { setForceSetup(false); setHub(await hubApi("/hub")); }}
      onLater={() => { sessionStorage.setItem("cage-hub-setup-later", "1"); setLater(true); setForceSetup(false); }}
    />;
  }
  return (
    <div className="hub">
      <div className="hub-frame">
      <nav className="hub-nav" aria-label={tr("全局管理")}>
        <div className="hub-brand"><img src={logo} alt="" width="28" height="28" /><strong>Cage</strong></div>
        {pages.map(p => (
          <button key={p.id} className={`hub-nav-link ${page === p.id ? "selected" : ""}`} aria-current={page === p.id ? "page" : undefined}
            onClick={() => navigate(p.id)}>
            <p.icon size={17} aria-hidden="true" />{labels[p.id]}
          </button>
        ))}
      </nav>
      <div className="hub-body">
      <main className="hub-main" aria-labelledby="hub-title">
        <header className="hub-header"><h1 id="hub-title">{labels[page]}</h1></header>
        <div className="hub-content">
          {page === "instances" && !hub?.base_ready && (
            <div className="hub-panel"><div className="hub-callout">
              <span>{tr("基础环境尚未准备好。实例要从基础环境复制系统和软件，请先完成首次设置。")}</span>
              <button className="primary" onClick={() => { sessionStorage.removeItem("cage-hub-setup-later"); setLater(false); setForceSetup(true); }}>{tr("继续首次设置")}</button>
            </div></div>
          )}
          {page === "instances" && <InstancesPage onProxies={() => navigate("proxies")} />}
          {page === "mail" && <MailPage />}
          {page === "apps" && <AppsPage initialTab={subpage} />}
          {page === "operations" && <OperationsPage />}
          {page === "proxies" && <ProxiesPage initialTab={subpage} storageRoot={hub?.root || ""} />}
          {page === "vault" && <VaultPage />}
          {page === "system" && <SystemPage hub={hub} onLanguage={async info => { await applyLanguage(info); setHub(info); }} />}
        </div>
      </main>
      </div>
      </div>
      <HubStatusBar />
    </div>
  );
}

createRoot(document.getElementById("root")).render(<Hub />);
