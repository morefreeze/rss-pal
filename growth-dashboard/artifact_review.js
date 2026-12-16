// Embedded in the existing Orca snapshots. The local page owns every write.
function attachReview(id, onBack, onChange) {
  if (!/^[a-zA-Z0-9_-]+$/.test(id)) return;
  const frame = document.createElement("iframe");
  const notice = document.createElement("div");
  const retry = document.createElement("button");
  const label = document.createElement("span");
  const local = "http://127.0.0.1:9987";
  let timer;
  let connected = false;
  let scrollStyle;
  frame.title = "稿件审批";
  frame.style.cssText = "position:fixed;inset:0;width:100%;height:100%;border:0;background:white;z-index:9999;display:none";
  notice.style.cssText = "padding:12px 16px;background:#fff6df;color:#683d00;font-size:14px;line-height:1.7;text-align:center";
  notice.setAttribute("role", "status");
  retry.textContent = "重新连接";
  retry.style.cssText = "font:inherit;margin-left:10px;color:#123f9e;border:1px solid #beccea;background:white;border-radius:6px;padding:4px 10px;cursor:pointer";
  notice.append(label, retry);
  document.body.prepend(notice);
  document.body.append(frame);

  // A long Orca filename can make the outer container wider than a phone.
  function fitScreen() {
    frame.style.maxWidth = window.screen.width + "px";
  }
  fitScreen();
  window.addEventListener("resize", fitScreen);

  function connect() {
    label.textContent = "正在连接本机审批服务…";
    retry.hidden = true;
    frame.src = local + "/review/" + encodeURIComponent(id) + "?embed=" + (onBack ? "queue" : "article");
    timer = setTimeout(() => {
      label.textContent = "当前为只读快照。请在运行看板的电脑上打开，检查 9987 服务和浏览器对 share.orca.dev 的本地网络访问权限。";
      retry.hidden = false;
    }, 4000);
  }

  function close() {
    clearTimeout(timer);
    window.removeEventListener("message", receive);
    window.removeEventListener("resize", fitScreen);
    if (connected) document.documentElement.style.overflow = scrollStyle;
    frame.remove();
    notice.remove();
  }

  function receive(event) {
    // Sandboxed Orca documents have opaque origins. Match the exact child window.
    if (event.source !== frame.contentWindow || !["null", local].includes(event.origin)) return;
    if (event.data === "rss-review-ready" && !connected) {
      clearTimeout(timer);
      connected = true;
      notice.remove();
      scrollStyle = document.documentElement.style.overflow;
      document.documentElement.style.overflow = "hidden";
      frame.style.display = "block";
      frame.focus();
    }
    if (!connected) return;
    if (event.data === "rss-review-changed") onChange?.();
    if (event.data === "rss-review-back" && onBack) {
      close();
      onBack();
    }
  }
  retry.onclick = connect;
  window.addEventListener("message", receive);
  connect();
  return close;
}
