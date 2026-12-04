import React, { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { KeyRound, Layers, Network, Settings } from "lucide-react";
import { applyInterfaceLanguage, prepareInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { hubApi, openSession } from "./api.mjs";
import { InstancesPage } from "./instances";
import { ProxiesPage } from "./proxies";
import { SystemPage } from "./system";
import { VaultPage } from "./vault";
import { AccountSetup } from "./account-setup";
import logo from "../logo.png";
import "../style.css";
import "./hub.css";

const pages = [
  { id: "instances", icon: Layers },
  { id: "proxies", icon: Network },
  { id: "vault", icon: KeyRound },
  { id: "system", icon: Settings },
];

function Hub() {
  const tr = useTranslation();
  const labels = { instances: tr("实例管理"), proxies: tr("代理管理"), vault: tr("密码保险箱"), system: tr("系统设置") };
  const [state, setState] = useState({ ready: false, error: "" });
  const [page, setPage] = useState(() => (pages.some(p => `#${p.id}` === location.hash) ? location.hash.slice(1) : "instances"));
  const [hub, setHub] = useState(null);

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

  if (!state.ready) {
    return (
      <main className="hub-start" role={state.error ? "alert" : "status"}>
        <img src={logo} alt="" width="56" height="56" />
        <p>{state.error || tr("正在打开全局管理…")}</p>
      </main>
    );
  }
  // An uninitialized global management first registers the shared account.
  if (hub && hub.account && !hub.account.exists) {
    return <AccountSetup onDone={async () => setHub(await hubApi("/hub"))} />;
  }
  return (
    <div className="hub">
      <nav className="hub-nav" aria-label={tr("全局管理")}>
        <div className="hub-brand"><img src={logo} alt="" width="28" height="28" /><strong>Cage</strong></div>
        {pages.map(p => (
          <button key={p.id} className={`hub-nav-link ${page === p.id ? "selected" : ""}`} aria-current={page === p.id ? "page" : undefined}
            onClick={() => { setPage(p.id); history.replaceState(null, "", "#" + p.id); }}>
            <p.icon size={17} aria-hidden="true" />{labels[p.id]}
          </button>
        ))}
      </nav>
      <main className="hub-main" aria-labelledby="hub-title">
        <header className="hub-header"><h1 id="hub-title">{labels[page]}</h1></header>
        <div className="hub-content">
          {page === "instances" && <InstancesPage onProxies={() => setPage("proxies")} />}
          {page === "proxies" && <ProxiesPage />}
          {page === "vault" && <VaultPage />}
          {page === "system" && <SystemPage hub={hub} onLanguage={async info => { await applyLanguage(info); setHub(info); }} />}
        </div>
      </main>
    </div>
  );
}

createRoot(document.getElementById("root")).render(<Hub />);
