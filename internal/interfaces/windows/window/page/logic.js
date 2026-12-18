// Everything here is plain calculation, so it can be tested without a browser.
"use strict";

const logic = (() => {
  const SECOND = 1000;
  const MINUTE = 60 * SECOND;
  const HOUR = 60 * MINUTE;
  const LIVE_WINDOW = 5 * MINUTE;

  /* Units */

  // scaled writes a value in the largest unit that keeps it at 1 or more. The
  // short form is for axes, where every value is round.
  function scaled(value, units, short) {
    let amount = Math.max(0, Number(value) || 0) / 1000;
    if (amount === 0) return `0 ${units[0]}`;
    if (amount < 0.05) return `<0.1 ${units[0]}`;
    const text = () => amount.toFixed(amount < 99.95 ? 1 : 0);
    let unit = 0;
    while (Number(text()) >= 1000 && unit < units.length - 1) {
      amount /= 1000;
      unit++;
    }
    return `${short ? Number(amount.toFixed(2)) : text()} ${units[unit]}`;
  }

  // Speeds are in bits per second, as internet plans are sold.
  const rate = (bitsPerSecond, short) => scaled(bitsPerSecond, ["kbps", "Mbps", "Gbps"], short);
  const bytes = (amount, short) => scaled(amount, ["KB", "MB", "GB", "TB"], short);

  function percent(part, whole) {
    const share = whole > 0 ? (part / whole) * 100 : 0;
    if (share > 0 && share < 1) return "<1%";
    return `${Math.round(share)}%`;
  }

  /* Periods, in the local calendar */

  // startOfDay returns the first moment of a local day, some days away from the
  // day of time. Adding 24 hours instead would be wrong when the clocks change.
  function startOfDay(time, days = 0) {
    const date = new Date(time);
    return new Date(date.getFullYear(), date.getMonth(), date.getDate() + days).getTime();
  }

  // period returns what to ask for, [from, to) in steps, and the time the graph
  // shows, [from, end). With byDay the hourly points must be added up into days.
  function period(id, now) {
    const hourly = (from, end, byDay = false) => {
      const steps = Math.max(1, Math.ceil((Math.min(now, end) - from) / HOUR));
      return { from, to: from + steps * HOUR, end, step: HOUR, byDay };
    };
    const tomorrow = startOfDay(now, 1);
    switch (id) {
      case "24h": {
        const step = 10 * MINUTE;
        const to = Math.ceil(now / step) * step;
        return { from: to - 24 * HOUR, to, end: to, step, byDay: false };
      }
      case "today": return hourly(startOfDay(now), tomorrow);
      case "yesterday": return hourly(startOfDay(now, -1), startOfDay(now));
      case "7d": return hourly(startOfDay(now, -6), tomorrow);
      case "30d": return hourly(startOfDay(now, -29), tomorrow, true);
      case "month": {
        const date = new Date(now);
        const from = new Date(date.getFullYear(), date.getMonth(), 1).getTime();
        return hourly(from, tomorrow, date.getDate() > 2); // one or two bars say little
      }
    }
    throw new Error(`unknown period ${id}`);
  }

  // days returns each local day that starts in [from, end).
  function days(from, end) {
    const list = [];
    for (let start = from; start < end;) {
      const next = startOfDay(start, 1);
      list.push({ start, end: next });
      start = next;
    }
    return list;
  }

  // buckets turns points into the bars to draw: one for each point, or one for
  // each local day, which may have 23 or 25 hours.
  function buckets(points, range) {
    if (!range.byDay) {
      return points.map((p) => ({ start: p.time, end: p.time + range.step, received: p.received, sent: p.sent }));
    }
    const list = days(range.from, range.end).map((day) => ({ ...day, received: 0, sent: 0 }));
    for (const p of points) {
      const day = list.find((d) => p.time >= d.start && p.time < d.end);
      if (!day) continue;
      day.received += p.received;
      day.sent += p.sent;
    }
    return list;
  }

  function total(items) {
    const sum = { received: 0, sent: 0 };
    for (const item of items) {
      sum.received += item.received;
      sum.sent += item.sent;
    }
    return sum;
  }

  /* Live */

  // mergeLive adds fresh points, where a newer copy of the same second wins, and
  // drops what is older than the graph. Points after now are from before the clock
  // was set back, and would hide the new ones.
  function mergeLive(points, fresh, now = Infinity) {
    const byTime = new Map(points.map((p) => [p.time, p]));
    for (const p of fresh) byTime.set(p.time, p);
    const merged = [...byTime.values()].filter((p) => p.time <= now + SECOND).sort((a, b) => a.time - b.time);
    const newest = merged.length ? merged[merged.length - 1].time : 0;
    return merged.filter((p) => p.time > newest - LIVE_WINDOW);
  }

  // liveColumns returns times in seconds, then download and upload speeds in bits
  // per second, uploads as negative numbers. A pause in the points becomes a gap,
  // not a line that invents traffic.
  function liveColumns(points) {
    const columns = [[], [], []];
    let previous = null;
    for (const p of points) {
      if (previous !== null && p.time - previous > 3 * SECOND) {
        columns[0].push((previous + SECOND) / 1000);
        columns[1].push(null);
        columns[2].push(null);
      }
      columns[0].push(p.time / 1000);
      columns[1].push(p.received * 8);
      columns[2].push(-p.sent * 8);
      previous = p.time;
    }
    return columns;
  }

  // rankLive keeps the list of busy apps calm: apps are ordered by their recent
  // traffic, not by the last second alone, and leave once they have been quiet.
  function rankLive(previous, apps) {
    const now = new Map(apps.map((usage) => [usage.app.id, usage]));
    const ranked = previous.map((old) => {
      const { app, received, sent } = now.get(old.app.id) ?? { app: old.app, received: 0, sent: 0 };
      now.delete(old.app.id);
      return { app, received, sent, score: old.score * 0.85 + received + sent };
    });
    for (const usage of now.values()) ranked.push({ ...usage, score: usage.received + usage.sent });
    return ranked.filter((a) => a.score >= 100).sort((a, b) => b.score - a.score || compareText(a.app.id, b.app.id));
  }

  /* Lists */

  const compareText = new Intl.Collator("en", { numeric: true, sensitivity: "base" }).compare;

  function sortApps(apps, key, descending) {
    const byName = (a, b) => compareText(a.app.name, b.app.name) || compareText(a.app.id, b.app.id);
    const compare = {
      name: byName,
      received: (a, b) => a.received - b.received,
      sent: (a, b) => a.sent - b.sent,
      total: (a, b) => a.received + a.sent - b.received - b.sent,
    }[key];
    return [...apps].sort((a, b) => (descending ? -1 : 1) * compare(a, b) || byName(a, b));
  }

  // alertDays groups alerts by local day, newest first.
  function alertDays(alerts) {
    const groups = [];
    for (const alert of [...alerts].sort((a, b) => b.time - a.time || b.id - a.id)) {
      const day = startOfDay(alert.time);
      if (groups.at(-1)?.day !== day) groups.push({ day, alerts: [] });
      groups.at(-1).alerts.push(alert);
    }
    return groups;
  }

  /* Graph scales */

  function niceCeil(value) {
    const power = 10 ** Math.floor(Math.log10(value));
    const step = [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8].find((s) => value <= s * power * (1 + 1e-9)) ?? 10;
    return step * power;
  }

  // valueRange returns the lowest and highest value of the axis. Downloads grow
  // up from zero and uploads grow down. The quieter side always keeps some room,
  // and an idle graph stays flat instead of blowing up a few bytes.
  function valueRange(received, sent, smallest) {
    const largest = Math.max(received, sent, smallest);
    const side = (value) => Math.max(value > 0 ? niceCeil(value * 1.05) : 0, largest * 0.25);
    return [-side(sent), side(received)];
  }

  // timeTicks returns round local times in [from, end], about every minute, hour
  // or day, and fewer when there would be more than most.
  function timeTicks(from, end, unit, most) {
    const sizes = { minute: [1, 5], hour: [1, 2, 3, 4, 6, 12], day: [1, 2, 3, 5, 7, 14] }[unit];
    let ticks = [];
    for (const size of sizes) {
      ticks = roundTimes(from, end, unit, size);
      if (ticks.length <= most) break;
    }
    return ticks;
  }

  function roundTimes(from, end, unit, size) {
    const times = [];
    if (unit === "minute") {
      for (let t = Math.ceil(from / (size * MINUTE)) * size * MINUTE; t <= end; t += size * MINUTE) times.push(t);
    } else if (unit === "day") {
      for (let t = from; t <= end; t = startOfDay(t, size)) times.push(t);
    } else {
      // Walking hour by hour stays right when the clocks change.
      const first = new Date(from);
      if (first.getMinutes() || first.getSeconds() || first.getMilliseconds()) first.setHours(first.getHours() + 1, 0, 0, 0);
      for (let t = first.getTime(); t <= end; t += HOUR) {
        if (new Date(t).getHours() % size === 0) times.push(t);
      }
    }
    return times;
  }

  // sparkline returns the SVG path, in a square of 100 by 100, of samples that
  // end at now and come every interval. A pause in the samples becomes a gap.
  function sparkline(samples, now, span, highest, interval = SECOND) {
    const pause = Math.max(5 * SECOND, 2.5 * interval);
    let path = "";
    let previous = -Infinity;
    for (const { time, value } of samples) {
      if (time <= now - span || value === null) continue;
      const x = 100 - ((now - time) / span) * 100;
      const y = 100 - (Math.min(value, highest) / highest) * 100;
      path += `${time - previous > pause ? "M" : "L"}${x.toFixed(2)} ${y.toFixed(2)}`;
      previous = time;
    }
    return path;
  }

  // quietAfter returns the age at which a reading that comes every interval is old.
  function quietAfter(interval = 0) {
    return Math.max(10 * SECOND, 3 * interval);
  }

  // notice explains what is wrong with the service, or returns null. since is the
  // time of the numbers on screen, or empty when there are none.
  function notice({ error, status }, since) {
    const old = since ? `The numbers below are from ${since} and are not live.` : "";
    if (error?.code === "not-installed") {
      return {
        title: "The background service is not installed",
        text: "It records which apps use the network. To install it, right-click the Usage Monitor icon near the clock and choose “Install background service”.",
        detail: old,
      };
    }
    if (error) {
      return {
        title: "Cannot reach the background service",
        text: "New traffic may not be recorded. Trying again every few seconds. If this does not go away, right-click the Usage Monitor icon near the clock and choose “Repair background service”.",
        detail: `${old} Details: ${error.message}`.trim(),
      };
    }
    if (!status?.problem) return null;
    return {
      title: status.notRecording ? "Traffic is not being recorded" : "Not everything is being saved",
      text: status.problem,
      detail: "What was recorded earlier is still shown.",
    };
  }

  return {
    quietAfter, notice, LIVE_WINDOW, rate, bytes, percent, startOfDay, period, days, buckets, total, mergeLive, liveColumns,
    rankLive, sortApps, alertDays, niceCeil, valueRange, timeTicks, sparkline,
  };
})();

if (typeof module !== "undefined") module.exports = logic;
