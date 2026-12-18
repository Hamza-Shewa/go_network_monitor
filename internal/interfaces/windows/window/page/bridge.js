// The only way out of the page: api(path) asks the service, and system() asks for
// the latest system reading. Both return promises.
"use strict";

const { api, system } = (() => {
  const waiting = new Map();
  let lastID = 0;

  function receive(reply) {
    // The tray asks an open window for another tab.
    if (reply.tab) {
      document.getElementById(`tab-${reply.tab}`)?.click();
      return;
    }
    const call = waiting.get(reply.id);
    if (!call) return;
    waiting.delete(reply.id);
    if (reply.error) call.reject(Object.assign(new Error(reply.error), { code: reply.code }));
    else call.resolve(reply.result ?? null);
  }

  // The preview server brings its own way to send; see cmd/pagepreview.
  let send = window.previewSend;
  if (!send) {
    const webview = window.chrome.webview;
    // Answers are objects. go-webview2 also echoes every request as a string.
    webview.addEventListener("message", (event) => {
      if (event.data && typeof event.data === "object") receive(event.data);
    });
    send = (message) => webview.postMessage(message);
  }

  function call(method, path) {
    return new Promise((resolve, reject) => {
      const id = ++lastID;
      waiting.set(id, { resolve, reject });
      send(JSON.stringify({ id, method, path }), receive);
    });
  }

  return { api: (path) => call("api", path), system: () => call("system") };
})();
