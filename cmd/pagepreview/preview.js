// Stands in for the window: sends each request to the preview server.
"use strict";

window.previewSend = async (message, receive) => {
  const state = new URLSearchParams(location.search).get("state") ?? "";
  const { id } = JSON.parse(message);
  try {
    const answer = await fetch(`/bridge?state=${encodeURIComponent(state)}`, { method: "POST", body: message });
    receive(await answer.json());
  } catch (error) {
    receive({ id, error: `The preview server did not answer: ${error.message}` });
  }
};
