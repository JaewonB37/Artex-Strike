/**
 * 어떤 chunk에도 의존하지 않는 리소스 실패 폴백.
 *
 * BuildGuard / AssetFailureGuard는 모두 React 컴포넌트다. 실패가 진입 chunk나
 * layout chunk 자체에서 일어나면 React가 아예 마운트되지 않아 두 가드 모두 실행되지 않고, 사용자는 흰 화면만 본다.
 * 이 스크립트는 HTML과 함께 내려가며(<head>에 인라인), 그런 상황에서 유일한 피드백 통로다.
 *
 * 안내 + 수동 다시 로드만 제공하고 자동으로 reload하지 않는다. 정말로 망가진 빌드가 사용자를 다시 로드 루프에 빠뜨려서는 안 된다.
 */
export function AssetBootScript() {
  const code = `
    (function () {
      var shown = false;
      function show() {
        if (shown) return;
        shown = true;
        try {
          var root = document.body || document.documentElement;
          if (!root) return;
          var box = document.createElement("div");
          box.setAttribute("role", "alert");
          box.style.cssText = "position:fixed;left:50%;bottom:16px;transform:translateX(-50%);" +
            "z-index:2147483647;max-width:92vw;display:flex;align-items:center;gap:12px;" +
            "padding:10px 14px;border-radius:8px;background:#18181b;color:#fafafa;" +
            "font:13px/1.5 system-ui,-apple-system,sans-serif;box-shadow:0 8px 24px rgba(0,0,0,.35)";
          var lang = String(navigator.language || "").toLowerCase();
          var zh = lang.indexOf("zh") === 0;
          var ko = lang.indexOf("ko") === 0;
          var text = document.createElement("span");
          text.textContent = ko ? "페이지 스크립트를 불러오지 못했습니다. 최신 버전이 아닐 수 있습니다." : zh ? "页面脚本加载失败，可能不是最新版本。" : "Page script failed to load — it may be outdated.";
          var button = document.createElement("button");
          button.type = "button";
          button.textContent = ko ? "새로고침" : zh ? "重新加载" : "Reload";
          button.style.cssText = "flex:none;padding:4px 10px;border-radius:6px;border:1px solid rgba(255,255,255,.4);" +
            "background:rgba(255,255,255,.12);color:inherit;font:inherit;cursor:pointer";
          button.onclick = function () { window.location.reload(); };
          box.appendChild(text);
          box.appendChild(button);
          root.appendChild(box);
        } catch (e) { /* 폴백도 실패하면 포기하고 새 오류를 던지지 않는다 */ }
      }

      function isNextAsset(url) {
        return typeof url === "string" && url.indexOf("/_next/") >= 0;
      }

      window.addEventListener("error", function (e) {
        var t = e && e.target;
        if (t && (t.tagName === "SCRIPT" || t.tagName === "LINK")) {
          if (isNextAsset(t.src || t.href)) show();
        }
      }, true);

      window.addEventListener("unhandledrejection", function (e) {
        var r = e && e.reason;
        var m = (r && (r.message || String(r))) || "";
        if (/ChunkLoadError|Loading chunk|dynamically imported module|module script failed|preload CSS/i.test(m)) show();
      });
    })();
  `;

  /* biome-ignore lint/security/noDangerouslySetInnerHtml: must run before hydration, without any chunk */
  return <script dangerouslySetInnerHTML={{ __html: code }} />;
}
