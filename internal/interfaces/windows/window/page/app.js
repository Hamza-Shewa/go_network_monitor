"use strict";

(() => {
  const $ = (id) => document.getElementById(id);
  const SVG = "http://www.w3.org/2000/svg";
  const NAMES = ["graph", "apps", "alerts", "system"];
  const ALERT_LIMIT = 200;
  const QUIET_AFTER = 10_000; // a reading older than this is not live

  /* Text */

  // The words are English, but the clock follows the user's own setting.
  const { hour12 } = new Intl.DateTimeFormat(undefined, { hour: "numeric" }).resolvedOptions();
  const formatter = (options) => {
    const format = new Intl.DateTimeFormat("en-GB", options);
    return (time) => format.format(time);
  };
  const clock = formatter({ hour: hour12 ? "numeric" : "2-digit", minute: "2-digit", hour12 });
  const clockSeconds = formatter({ hour: hour12 ? "numeric" : "2-digit", minute: "2-digit", second: "2-digit", hour12 });
  const weekday = formatter({ weekday: "short", day: "numeric" });
  const shortDate = formatter({ day: "numeric", month: "short" });
  const dayName = formatter({ weekday: "short", day: "numeric", month: "short" });
  const longDay = formatter({ weekday: "long", day: "numeric", month: "long" });
  const longDayYear = formatter({ weekday: "long", day: "numeric", month: "long", year: "numeric" });

  function dayHeading(day) {
    if (day === logic.startOfDay(Date.now())) return "Today";
    if (day === logic.startOfDay(Date.now(), -1)) return "Yesterday";
    return new Date(day).getFullYear() === new Date().getFullYear() ? longDay(day) : longDayYear(day);
  }

  // setText leaves equal text alone, so that screen readers do not repeat it.
  function setText(node, text) {
    if (node.textContent !== text) node.textContent = text;
  }

  // message shows text in place of data. Loading is only shown when it lasts.
  function message(id, text, loading = false) {
    setText($(id), text);
    $(id).classList.toggle("loading", loading);
  }

  function icon(name) {
    const svg = document.createElementNS(SVG, "svg");
    svg.setAttribute("class", "icon");
    svg.setAttribute("aria-hidden", "true");
    const use = document.createElementNS(SVG, "use");
    use.setAttribute("href", `#icon-${name}`);
    svg.append(use);
    return svg;
  }

  // makeFigures fills a box with the two large numbers and returns a function
  // that updates them.
  function makeFigures(box) {
    const [down, up] = ["down", "up"].map((kind) => {
      const figure = element("div", `figure ${kind}`);
      const badge = element("span", "badge");
      badge.append(icon(kind));
      const text = element("div");
      const label = element("div", "label");
      const value = element("div", "value");
      text.append(label, value);
      figure.append(badge, text);
      box.append(figure);
      return { label, value };
    });
    return (labels, values) => {
      setText(down.label, labels[0]);
      setText(up.label, labels[1]);
      setText(down.value, values[0]);
      setText(up.value, values[1]);
    };
  }

  /* Polling */

  // poller repeats run while it is started. It never overlaps calls: the next one
  // starts interval milliseconds after the last one started, or when it is done.
  function poller(run, interval) {
    let timer = 0;
    let active = false;
    let busy = false;
    let again = false;
    async function tick() {
      clearTimeout(timer);
      if (busy) {
        again = true;
        return;
      }
      busy = true;
      again = false;
      const began = Date.now();
      try {
        await run();
      } finally {
        busy = false;
        if (active) timer = setTimeout(tick, again ? 0 : Math.max(0, interval() - (Date.now() - began)));
      }
    }
    return {
      set(on) {
        if (on === active) return;
        active = on;
        if (on) tick();
        else clearTimeout(timer);
      },
      // now runs at once, or again right after the call that is under way.
      now() {
        if (active) tick();
      },
    };
  }

  /* The service */

  const service = { status: null, error: null };

  async function checkService() {
    const failed = service.error !== null;
    try {
      service.status = await api("/v1/status");
      service.error = null;
    } catch (error) {
      service.error = error;
    }
    if (failed && !service.error) views[active].refresh(); // it is back
    renderNotice();
    views[active].render();
  }

  function noticeText(view) {
    const { error, status } = service;
    if (error) {
      const old = view.updated ? `The numbers below are from ${clockSeconds(view.updated)} and are not live.` : "";
      if (error.code === "not-installed") {
        return {
          title: "The background service is not installed",
          text: "It records which apps use the network. To install it, right-click the Usage Monitor icon near the clock and choose “Install background service”.",
          detail: old,
        };
      }
      return {
        title: "Cannot reach the background service",
        text: "New traffic may not be recorded. Trying again every few seconds. If this does not go away, right-click the Usage Monitor icon near the clock and choose “Repair background service”.",
        detail: old || `Details: ${error.message}`,
      };
    }
    if (status?.problem) {
      return { title: "Traffic is not being recorded", text: status.problem, detail: "What was recorded earlier is still shown." };
    }
    return null;
  }

  function renderNotice() {
    const view = views[active];
    const notice = view.needsService ? noticeText(view) : null;
    // Without any data there is nothing to show but the notice.
    const full = service.error !== null && view.needsService && !view.updated;
    $("notice").classList.toggle("full", full);
    $(`view-${active}`).hidden = full;
    $("notice-box").hidden = !notice;
    if (!notice) return;
    setText($("notice-title"), notice.title);
    setText($("notice-text"), notice.text);
    setText($("notice-detail"), notice.detail);
  }

  const servicePoller = poller(checkService, () => (service.error ? 3_000 : 10_000));

  /* Shared by the graph and the apps */

  const LIVE_LABELS = ["Download", "Upload"];
  const AMOUNT_LABELS = ["Received", "Sent"];

  const between = (range) => `from=${range.from}&to=${range.to}`;
  const seriesPath = (range, app) =>
    `/v1/series?${between(range)}&step=${range.step / 1000}${app ? `&app=${encodeURIComponent(app.id)}` : ""}`;

  // showAmounts draws how much was moved in each step of a period.
  function showAmounts(chart, range, buckets) {
    const middle = (b) => (b.start + b.end) / 2;
    const severalDays = range.end - range.from > 2 * 24 * 3600_000;
    chart.show({
      bars: true,
      columns: [
        buckets.map((b) => middle(b) / 1000),
        buckets.map((b) => b.received),
        buckets.map((b) => -b.sent),
      ],
      labels: AMOUNT_LABELS,
      from: range.from,
      end: range.end,
      smallest: 1e6,
      value: logic.bytes,
      when: (i) => {
        const { start, end } = buckets[i];
        return range.byDay ? longDay(start) : `${dayName(start)}, ${clock(start)} – ${clock(end)}`;
      },
      ticks: (most) => {
        if (!range.byDay) return logic.timeTicks(range.from, range.end, severalDays ? "day" : "hour", most);
        const every = Math.ceil(buckets.length / most);
        return buckets.filter((b, i) => i % every === 0).map(middle);
      },
      tick: range.byDay ? shortDate : severalDays ? weekday : clock,
    });
  }

  function makePeriods(box, name, choices, chosen, onChange) {
    for (const [id, text] of choices) {
      const input = element("input");
      input.type = "radio";
      input.name = name;
      input.value = id;
      input.checked = id === chosen;
      input.addEventListener("change", () => onChange(id));
      const label = element("label");
      label.append(input, element("span", "", text));
      box.append(label);
    }
  }

  /* Graph */

  function makeGraphView() {
    const titles = { "24h": "Top apps, 24 hours", "7d": "Top apps, 7 days", "30d": "Top apps, 30 days" };
    const chart = new TrafficChart($("graph-chart"), "Traffic graph");
    const setFigures = makeFigures($("graph-figures"));
    const live = { points: [], apps: [], loaded: false, failed: false, slow: false };
    let history = null; // { id, range, buckets, apps, at }
    let historyError = null;
    let period = "live";
    let drawn = null; // the period on screen

    async function loadLive() {
      const newest = live.points.at(-1)?.time ?? 0;
      // After a pause, or when the clock was changed, start again.
      const restart = Math.abs(Date.now() - newest) > QUIET_AFTER;
      const slow = setTimeout(() => {
        live.slow = true;
        render();
      }, 3_000);
      try {
        const answer = await api(restart ? "/v1/live" : `/v1/live?after=${newest}`);
        const points = answer.points ?? [];
        // Without newer points, keep the old ones on screen; they are marked old.
        if (!restart || points.length) live.points = logic.mergeLive(restart ? [] : live.points, points);
        live.apps = logic.rankLive(live.apps, answer.apps ?? []);
        live.loaded = true;
        live.failed = false;
      } catch {
        live.failed = true;
        servicePoller.now();
      }
      clearTimeout(slow);
      live.slow = false;
      render();
    }

    async function loadHistory() {
      const id = period;
      if (id === "live") return;
      const range = logic.period(id, Date.now());
      try {
        const [points, apps] = await Promise.all([api(seriesPath(range)), api(`/v1/apps?${between(range)}`)]);
        history = { id, range, buckets: logic.buckets(points ?? [], range), apps: apps ?? [], at: Date.now() };
        historyError = null;
      } catch (error) {
        historyError = error;
        servicePoller.now();
      }
      render();
    }

    const pollers = {
      live: poller(loadLive, () => 1_000),
      history: poller(loadHistory, () => (historyError ? 5_000 : 60_000)),
    };

    function showList(apps, title, labels, format, emptyText) {
      setText($("graph-apps-title"), title);
      $("graph-apps").hidden = !apps.length;
      $("graph-apps").replaceChildren(...apps.map((usage) => {
        const item = element("li");
        const name = element("div", "ellipsis", usage.app.name);
        name.title = usage.app.path || usage.app.name;
        const amounts = element("div", "amounts");
        for (const [kind, amount, label] of [["down", usage.received, labels[0]], ["up", usage.sent, labels[1]]]) {
          const part = element("span", kind);
          part.append(icon(kind), element("span", "sr-only", `${label} `), format(amount));
          amounts.append(part);
        }
        item.append(name, amounts);
        return item;
      }));
      message("graph-apps-message", apps.length ? "" : emptyText);
    }

    function setStale(stale) {
      for (const id of ["graph-figures", "graph-chart", "graph-apps"]) $(id).classList.toggle("stale", stale);
    }

    function renderLive() {
      const newest = live.points.at(-1);
      $("graph-chart").hidden = !newest;
      if (!newest) {
        setFigures(LIVE_LABELS, ["–", "–"]);
        setStale(false);
        message("graph-message", live.loaded ? "Waiting for the first reading." : "Loading…", !live.loaded);
        showList([], "Active apps", LIVE_LABELS, logic.rate, live.loaded ? "Apps show up here while they use the network." : "");
        return;
      }
      const quiet = Math.abs(Date.now() - newest.time) > QUIET_AFTER;
      const stale = live.failed || live.slow || quiet || Boolean(service.status?.problem);
      setStale(stale);
      setFigures(LIVE_LABELS, [logic.rate(newest.received * 8), logic.rate(newest.sent * 8)]);
      const explained = service.error || service.status?.problem; // by the notice
      message("graph-message", quiet && !explained ? `No new readings since ${clockSeconds(newest.time)}.` : "");
      chart.show({
        bars: false,
        columns: logic.liveColumns(live.points),
        labels: LIVE_LABELS,
        from: newest.time - logic.LIVE_WINDOW,
        end: newest.time,
        smallest: 1e5,
        value: logic.rate,
        when(i) { return clockSeconds(this.columns[0][i] * 1000); },
        ticks(most) { return logic.timeTicks(this.from, this.end, "minute", most); },
        tick: clock,
      });
      showList(live.apps.slice(0, 20).map((a) => ({ ...a, received: a.received * 8, sent: a.sent * 8 })),
        "Active apps", LIVE_LABELS, logic.rate, stale ? "Not known right now." : "No app is using the network right now.");
    }

    function renderHistory() {
      if (history?.id !== period) {
        // Keep the previous period in view, faded, until this one arrives.
        if (historyError) {
          $("graph-chart").hidden = true;
          setFigures(AMOUNT_LABELS, ["–", "–"]);
          showList([], titles[period], AMOUNT_LABELS, logic.bytes, "");
          message("graph-message", `This period could not be loaded. Trying again. (${historyError.message})`);
          drawn = null;
        } else if (drawn) {
          setStale(true);
          return false;
        } else {
          $("graph-chart").hidden = true;
          setFigures(AMOUNT_LABELS, ["–", "–"]);
          showList([], titles[period], AMOUNT_LABELS, logic.bytes, "");
          message("graph-message", "Loading…", true);
        }
        setStale(false);
        return false;
      }
      const sum = logic.total(history.buckets);
      const empty = sum.received + sum.sent === 0;
      setStale(historyError !== null);
      setFigures(AMOUNT_LABELS, [logic.bytes(sum.received), logic.bytes(sum.sent)]);
      $("graph-chart").hidden = empty;
      message("graph-message", empty ? "No traffic was recorded in this period." : historyError ? "The newest traffic could not be loaded. Trying again." : "");
      if (!empty) showAmounts(chart, history.range, history.buckets);
      const top = logic.sortApps(history.apps, "total", true).slice(0, 20);
      showList(top, titles[period], AMOUNT_LABELS, logic.bytes, "No apps in this period.");
      return true;
    }

    function render() {
      if (period === "live") {
        renderLive();
        drawn = live.points.length ? "live" : null;
      } else if (renderHistory()) {
        drawn = period;
      }
      renderNotice();
    }

    makePeriods($("graph-periods"), "graph-period",
      [["live", "Live"], ["24h", "24 hours"], ["7d", "7 days"], ["30d", "30 days"]], period, (id) => {
        period = id;
        historyError = null;
        poll(true);
        pollers.history.now();
        render();
      });

    function poll(on) {
      pollers.live.set(on && period === "live");
      pollers.history.set(on && period !== "live");
    }

    return {
      needsService: true,
      get updated() {
        return period === "live" ? live.points.at(-1)?.time : history?.id === period ? history.at : undefined;
      },
      poll,
      refresh() {
        pollers.live.now();
        pollers.history.now();
      },
      render,
    };
  }

  /* Apps */

  function makeAppsView() {
    const COLUMNS = [["name", "App"], ["received", "Received"], ["sent", "Sent"], ["total", "Total"]];
    const chart = new TrafficChart($("app-chart"), "Traffic graph of this app");
    const setFigures = makeFigures($("app-figures"));
    let period = "today";
    let sort = { key: "total", descending: true };
    let list = null; // { id, apps, at }
    let selected = null; // the app whose graph is open
    let detail = null; // { id, app, range, buckets, at }
    let error = null;

    async function load() {
      const id = period;
      const app = selected;
      const range = logic.period(id, Date.now());
      try {
        const [apps, points] = await Promise.all([
          api(`/v1/apps?${between(range)}`),
          app ? api(seriesPath(range, app)) : null,
        ]);
        list = { id, apps: apps ?? [], at: Date.now() };
        if (app) detail = { id, app, range, buckets: logic.buckets(points ?? [], range), at: Date.now() };
        error = null;
      } catch (reason) {
        error = reason;
        servicePoller.now();
      }
      render();
    }
    const loader = poller(load, () => (error ? 5_000 : 60_000));

    function reload() {
      error = null;
      loader.now();
      render();
    }

    function select(app) {
      const closed = selected;
      selected = app;
      reload();
      if (app) $("app-back").focus();
      else focusApp(closed.id);
    }

    function focusApp(id) {
      [...$("apps-body").querySelectorAll("button")].find((button) => button.dataset.app === id)?.focus();
    }

    function buildHead() {
      const head = COLUMNS.map(([key, text]) => {
        const cell = element("th");
        cell.scope = "col";
        const button = element("button", "", text);
        button.addEventListener("click", () => {
          // A new column starts with its most useful end: A first, or most first.
          sort = { key, descending: sort.key === key ? !sort.descending : key !== "name" };
          render();
        });
        cell.append(button);
        return cell;
      });
      const share = element("th", "", "Share of total");
      share.scope = "col";
      $("apps-head").append(...head, share);
    }

    function row(usage, sum) {
      const line = element("tr");
      const name = element("td");
      const button = element("button", "ellipsis", usage.app.name);
      button.dataset.app = usage.app.id;
      button.title = usage.app.path || usage.app.name;
      name.append(button);
      line.addEventListener("click", () => select(usage.app));

      const amount = usage.received + usage.sent;
      const share = element("div", "share");
      const bar = element("div", "bar");
      bar.setAttribute("aria-hidden", "true");
      for (const [kind, part] of [["down", usage.received], ["up", usage.sent]]) {
        if (!part) continue;
        const piece = element("span", kind);
        piece.style.inlineSize = `${(part / sum) * 100}%`;
        bar.append(piece);
      }
      share.append(bar, element("span", "percent", logic.percent(amount, sum)));
      const shareCell = element("td");
      shareCell.append(share);

      line.append(name, element("td", "", logic.bytes(usage.received)), element("td", "", logic.bytes(usage.sent)),
        element("td", "", logic.bytes(amount)), shareCell);
      return line;
    }

    function renderList() {
      const apps = list?.apps ?? [];
      const current = list?.id === period;
      const sum = logic.total(apps);
      const whole = sum.received + sum.sent;
      COLUMNS.forEach(([key], i) => {
        const cell = $("apps-head").children[i];
        if (key === sort.key) cell.setAttribute("aria-sort", sort.descending ? "descending" : "ascending");
        else cell.removeAttribute("aria-sort");
      });

      const focused = document.activeElement?.dataset?.app;
      $("apps-body").replaceChildren(...logic.sortApps(apps, sort.key, sort.descending).map((usage) => row(usage, whole)));
      if (focused !== undefined) focusApp(focused);
      $("apps-table").hidden = !apps.length;
      $("apps-table").classList.toggle("stale", !current || error !== null);
      setText($("apps-summary"), error && apps.length ? "The newest traffic could not be loaded. Trying again." : current && apps.length ? `${apps.length} ${apps.length === 1 ? "app" : "apps"}, ${logic.bytes(whole)}` : "");

      if (apps.length) message("apps-message", "");
      else if (error) message("apps-message", `This period could not be loaded. Trying again. (${error.message})`);
      else if (!current) message("apps-message", "Loading…", true);
      else message("apps-message", "No traffic was recorded in this period.");
    }

    function renderDetail() {
      setText($("app-name"), selected.name);
      setText($("app-path"), selected.path ?? "");
      const same = detail?.app.id === selected.id;
      const current = same && detail.id === period;
      const sum = logic.total(same ? detail.buckets : []);
      const empty = sum.received + sum.sent === 0;
      const stale = same && (!current || error !== null);
      $("app-figures").classList.toggle("stale", stale);
      $("app-chart").classList.toggle("stale", stale);
      setFigures(AMOUNT_LABELS, same ? [logic.bytes(sum.received), logic.bytes(sum.sent)] : ["–", "–"]);
      $("app-chart").hidden = empty;
      if (!empty) showAmounts(chart, detail.range, detail.buckets);

      if (!empty) message("app-message", "");
      else if (error) message("app-message", `This graph could not be loaded. Trying again. (${error.message})`);
      else if (!current) message("app-message", "Loading…", true);
      else message("app-message", "This app did not use the network in this period.");
    }

    function render() {
      $("apps-list").hidden = selected !== null;
      $("app-detail").hidden = selected === null;
      renderList();
      if (selected) renderDetail();
      renderNotice();
    }

    buildHead();
    makePeriods($("apps-periods"), "apps-period",
      [["today", "Today"], ["yesterday", "Yesterday"], ["7d", "Last 7 days"], ["month", "This month"], ["30d", "Last 30 days"]],
      period, (id) => {
        period = id;
        reload();
      });
    $("app-back").addEventListener("click", () => select(null));
    $("app-detail").addEventListener("keydown", (event) => {
      if (event.key === "Escape") select(null);
    });

    return {
      needsService: true,
      get updated() { return list?.at; },
      poll: loader.set,
      refresh: loader.now,
      render,
    };
  }

  /* Alerts */

  function makeAlertsView() {
    let alerts = null;
    let error = null;
    let at;

    async function load() {
      try {
        alerts = (await api(`/v1/alerts?limit=${ALERT_LIMIT}`)) ?? [];
        at = Date.now();
        error = null;
      } catch (reason) {
        error = reason;
        servicePoller.now();
      }
      render();
    }
    const loader = poller(load, () => (error ? 5_000 : 15_000));

    function item(alert) {
      const line = element("li");
      const time = element("time", "", clock(alert.time));
      time.dateTime = new Date(alert.time).toISOString();
      const what = element("div", "what");
      what.append(element("div", "name", alert.app.name));
      if (alert.app.path) what.append(element("div", "path", alert.app.path));
      line.append(time, what);
      if (alert.silent) line.append(element("span", "tag", "Found while learning"));
      return line;
    }

    let shown = ""; // what the list was built from, to leave selected text alone
    function render() {
      const until = service.status?.learningUntil;
      setText($("alerts-intro"), until > Date.now()
        ? `Learning which apps this computer uses until ${longDay(until)}, ${clock(until)}. Until then, new apps are listed here without a pop-up.`
        : alerts?.length ? "Each app is listed once, the first time it uses the network." : "");

      const key = JSON.stringify([logic.startOfDay(Date.now()), alerts]);
      if (key !== shown) {
        shown = key;
        $("alerts-list").replaceChildren(...logic.alertDays(alerts ?? []).flatMap((group) => {
          const list = element("ul");
          list.append(...group.alerts.map(item));
          return [element("h3", "", dayHeading(group.day)), list];
        }));
      }
      if (alerts?.length) message("alerts-message", alerts.length >= ALERT_LIMIT ? `Only the newest ${ALERT_LIMIT} are shown.` : "");
      else if (error) message("alerts-message", `Alerts could not be loaded. Trying again. (${error.message})`);
      else if (!alerts) message("alerts-message", "Loading…", true);
      else message("alerts-message", "No alerts yet. An app is listed here the first time it uses the network.");
      renderNotice();
    }

    return {
      needsService: true,
      get updated() { return at; },
      poll: loader.set,
      refresh: loader.now,
      render,
    };
  }

  /* System */

  function makeSystemView() {
    const SPAN = 2 * 60_000; // what the small graphs show
    let reading = null;
    let loaded = false;
    let missing = false; // there is no reading any more
    let history = []; // readings within SPAN
    const tiles = {};
    for (const [key, title] of [
      ["cpu", "CPU"], ["memory", "Memory"], ["latency", "Latency"],
      ["gpu", "GPU"], ["gpuMemory", "GPU memory"], ["failed", "Failed connections"],
    ]) {
      const tile = element("div", "card tile");
      const value = element("div", "value");
      const detail = element("div", "detail");
      const spark = document.createElementNS(SVG, "svg");
      spark.setAttribute("class", "spark");
      spark.setAttribute("aria-hidden", "true");
      spark.setAttribute("viewBox", "0 0 100 100");
      spark.setAttribute("preserveAspectRatio", "none");
      const line = document.createElementNS(SVG, "path");
      spark.append(line);
      tile.append(element("h2", "", title), value, detail, spark);
      $("system-tiles").append(tile);
      tiles[key] = (text, note, pick, highest) => {
        setText(value, text);
        setText(detail, note);
        const samples = history.map((r) => ({ time: r.time, value: pick(r) }));
        const path = logic.sparkline(samples, reading.time, SPAN, highest ?? 100);
        line.setAttribute("d", path);
        spark.toggleAttribute("hidden", !path);
      };
    }

    async function load() {
      try {
        const answer = await system();
        loaded = true;
        missing = !answer;
        if (answer && answer.time !== reading?.time) {
          reading = answer;
          history = [...history.filter((r) => Math.abs(answer.time - r.time) < SPAN), answer];
        }
      } catch {
        // The last reading stays, and is marked old once it is.
      }
      render();
    }
    const loader = poller(load, () => 1_000);

    const round = (percent) => `${Math.round(percent)}%`;
    const share = (used, whole) => (whole > 0 ? (used / whole) * 100 : 0);
    const memory = (r) => share(r.memoryUsed, r.memoryTotal);
    const gpuMemory = (r) => share(r.gpuMemoryUsed, r.gpuMemoryTotal);
    const latency = (r) => (r.probe.available && r.probe.latencyMs > 0 ? r.probe.latencyMs : null);
    const nothing = () => null;

    function render() {
      $("system-tiles").hidden = !reading;
      message("system-message", reading ? "" : loaded ? "Waiting for the first reading." : "Loading…", !loaded);
      if (!reading) return;
      const old = missing || Math.abs(Date.now() - reading.time) > QUIET_AFTER;
      $("system-tiles").classList.toggle("stale", old);
      setText($("system-intro"), old ? `No new readings since ${clockSeconds(reading.time)}.` : "The graphs show the last 2 minutes.");

      const { probe } = reading;
      tiles.cpu(round(reading.cpuPercent), "", (r) => r.cpuPercent);
      tiles.memory(round(memory(reading)), `${gigabytes(reading.memoryUsed)} of ${gigabytes(reading.memoryTotal)} GB`, memory);

      if (reading.gpuAvailable) tiles.gpu(round(reading.gpuPercent), reading.gpuName, (r) => r.gpuPercent);
      else tiles.gpu("–", "Not available on this computer", nothing);
      if (reading.gpuAvailable && reading.gpuMemoryTotal > 0) {
        tiles.gpuMemory(round(gpuMemory(reading)), `${gigabytes(reading.gpuMemoryUsed)} of ${gigabytes(reading.gpuMemoryTotal)} GB`, gpuMemory);
      } else {
        tiles.gpuMemory("–", "Not available on this computer", nothing);
      }

      const now = latency(reading);
      const target = probe.target ? `Connecting to ${probe.target}` : "";
      const slowest = Math.max(50, ...history.map((r) => latency(r) ?? 0));
      tiles.latency(!probe.available ? "–" : now === null ? "No answer" : `${now < 10 ? now.toFixed(1) : Math.round(now)} ms`,
        probe.available ? target : "Not measured yet", latency, slowest);
      tiles.failed(probe.available ? round(probe.failedPercent) : "–", probe.available ? "Of the latest checks" : "Not measured yet",
        (r) => (r.probe.available ? r.probe.failedPercent : null));
    }

    return { needsService: false, updated: undefined, poll: loader.set, refresh: loader.now, render };
  }

  // Memory is counted in units of 1024, as Windows itself shows it. Traffic is not.
  const gigabytes = (amount) => (amount / 2 ** 30).toFixed(1);

  /* Tabs */

  const views = { graph: makeGraphView(), apps: makeAppsView(), alerts: makeAlertsView(), system: makeSystemView() };
  let active = NAMES.includes(document.documentElement.dataset.tab) ? document.documentElement.dataset.tab : "graph";

  function open(name) {
    active = name;
    for (const other of NAMES) {
      const chosen = other === name;
      $(`tab-${other}`).setAttribute("aria-selected", String(chosen));
      $(`tab-${other}`).tabIndex = chosen ? 0 : -1;
      $(`view-${other}`).hidden = !chosen;
    }
    poll();
    views[name].render();
    renderNotice();
  }

  // poll only asks the service for what can be seen.
  function poll() {
    const visible = !document.hidden;
    servicePoller.set(visible);
    // System readings cost nothing and fill the small graphs before they are seen.
    for (const name of NAMES) views[name].poll(visible && (name === active || name === "system"));
  }

  for (const name of NAMES) $(`tab-${name}`).addEventListener("click", () => open(name));
  $("tab-graph").parentElement.addEventListener("keydown", (event) => {
    const here = NAMES.indexOf(active);
    const step = document.documentElement.dir === "rtl" ? -1 : 1;
    const next = {
      ArrowRight: (here + step + NAMES.length) % NAMES.length,
      ArrowLeft: (here - step + NAMES.length) % NAMES.length,
      Home: 0,
      End: NAMES.length - 1,
    }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    open(NAMES[next]);
    $(`tab-${NAMES[next]}`).focus();
  });
  document.addEventListener("visibilitychange", poll);
  // Dropping a file on the window would open it in place of this page.
  for (const type of ["dragover", "drop"]) document.addEventListener(type, (event) => event.preventDefault());

  open(active);
})();
