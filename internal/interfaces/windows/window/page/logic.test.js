// Run with: node --test internal/interfaces/windows/window/page/logic.test.js
"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const logic = require("./logic.js");

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

// inZone runs check as if the computer were in another time zone.
function inZone(zone, check) {
  const before = process.env.TZ;
  process.env.TZ = zone;
  try {
    check();
  } finally {
    if (before === undefined) delete process.env.TZ;
    else process.env.TZ = before;
  }
}

test("speeds use decimal bits per second", () => {
  const cases = [
    [0, "0 kbps"], [10, "<0.1 kbps"], [400, "0.4 kbps"], [12_345, "12.3 kbps"], [128_000, "128 kbps"],
    [999_400, "999 kbps"], [999_600, "1.0 Mbps"], [12_400_000, "12.4 Mbps"], [2_500_000_000, "2.5 Gbps"],
    [-5, "0 kbps"], [NaN, "0 kbps"],
  ];
  for (const [value, want] of cases) assert.equal(logic.rate(value), want, `rate(${value})`);
});

test("amounts use decimal bytes", () => {
  const cases = [
    [0, "0 KB"], [1, "<0.1 KB"], [512, "0.5 KB"], [99_960, "100 KB"], [1_000_000, "1.0 MB"],
    [1_048_576, "1.0 MB"], [5_230_000_000, "5.2 GB"], [1_100_000_000_000, "1.1 TB"], [4_000_000_000_000_000, "4000 TB"],
  ];
  for (const [value, want] of cases) assert.equal(logic.bytes(value), want, `bytes(${value})`);
});

test("axis texts drop zeros but keep every step apart", () => {
  assert.deepEqual([250e6, 1e9, 1.25e9, 2e9].map((v) => logic.bytes(v, true)), ["250 MB", "1 GB", "1.25 GB", "2 GB"]);
});

test("percent never hides a small share", () => {
  assert.deepEqual([[0, 10], [0, 0], [1, 1000], [1, 3], [5, 5]].map(([a, b]) => logic.percent(a, b)), ["0%", "0%", "<1%", "33%", "100%"]);
});

test("periods follow the local calendar", () => {
  inZone("Africa/Tripoli", () => {
    const at = (...parts) => new Date(...parts).getTime();
    const now = at(2026, 11, 18, 13, 5);
    const cases = {
      today: [at(2026, 11, 18), at(2026, 11, 18, 14), at(2026, 11, 19), false],
      yesterday: [at(2026, 11, 17), at(2026, 11, 18), at(2026, 11, 18), false],
      "7d": [at(2026, 11, 12), at(2026, 11, 18, 14), at(2026, 11, 19), false],
      month: [at(2026, 11, 1), at(2026, 11, 18, 14), at(2026, 11, 19), true],
      "30d": [at(2026, 10, 19), at(2026, 11, 18, 14), at(2026, 11, 19), true],
    };
    for (const [id, [from, to, end, byDay]] of Object.entries(cases)) {
      assert.deepEqual(logic.period(id, now), { from, to, end, step: HOUR, byDay }, id);
    }
    const day = logic.period("24h", now);
    assert.deepEqual(day, { from: at(2026, 11, 17, 13, 10), to: at(2026, 11, 18, 13, 10), end: at(2026, 11, 18, 13, 10), step: 10 * MINUTE, byDay: false });
  });
  assert.throws(() => logic.period("year", 0));
});

test("a period is never empty, even at midnight", () => {
  const midnight = new Date(2026, 11, 18).getTime();
  const { from, to } = logic.period("today", midnight);
  assert.equal(from, midnight);
  assert.equal(to, midnight + HOUR);
});

test("the first days of a month are shown by the hour", () => {
  assert.equal(logic.period("month", new Date(2026, 11, 2, 9).getTime()).byDay, false);
  assert.equal(logic.period("month", new Date(2026, 11, 3, 9).getTime()).byDay, true);
});

test("every request stays within what the service accepts", () => {
  const now = new Date(2026, 11, 31, 23, 59).getTime();
  for (const id of ["24h", "today", "yesterday", "7d", "month", "30d"]) {
    const { from, to, step } = logic.period(id, now);
    assert.ok(step >= MINUTE, id);
    assert.equal((to - from) % step, 0, id);
    assert.ok((to - from) / step <= 5000, id);
  }
});

test("days have 23 or 25 hours when the clocks change", () => {
  inZone("America/New_York", () => {
    const hoursOf = (day) => (day.end - day.start) / HOUR;
    // 8 March and 1 November 2026.
    const spring = logic.period("30d", new Date(2026, 2, 20, 12).getTime());
    assert.deepEqual(logic.days(spring.from, spring.end).map(hoursOf).filter((h) => h !== 24), [23]);
    assert.equal(logic.days(spring.from, spring.end).length, 30);
    const autumn = logic.period("30d", new Date(2026, 10, 10, 12).getTime());
    assert.deepEqual(logic.days(autumn.from, autumn.end).map(hoursOf).filter((h) => h !== 24), [25]);
    const yesterday = logic.period("yesterday", new Date(2026, 10, 2, 12).getTime());
    assert.equal((yesterday.to - yesterday.from) / HOUR, 25);
  });
});

test("a day whose midnight does not exist starts at one o'clock", () => {
  inZone("Africa/Cairo", () => {
    const start = logic.startOfDay(new Date(2026, 3, 24, 15).getTime()); // clocks jump at 00:00
    assert.equal(new Date(start).getHours(), 1);
    const list = logic.days(logic.startOfDay(start, -1), logic.startOfDay(start, 2));
    assert.deepEqual(list.map((d) => (d.end - d.start) / HOUR), [24, 23, 24]);
  });
});

test("hours are added to the local day they belong to", () => {
  inZone("America/New_York", () => {
    const range = { from: new Date(2026, 9, 31).getTime(), end: new Date(2026, 10, 3).getTime(), step: HOUR, byDay: true };
    const points = [];
    for (let t = range.from; t < range.end; t += HOUR) points.push({ time: t, received: 1, sent: 2 });
    const bars = logic.buckets(points, range);
    assert.deepEqual(bars.map((b) => b.received), [24, 25, 24]);
    assert.deepEqual(bars.map((b) => b.sent), [48, 50, 48]);
    assert.deepEqual(bars.map((b) => new Date(b.start).getDate()), [31, 1, 2]);
  });
});

test("days without points stay in view and foreign points are left out", () => {
  const range = { from: new Date(2026, 5, 1).getTime(), end: new Date(2026, 5, 4).getTime(), step: HOUR, byDay: true };
  const bars = logic.buckets([
    { time: range.from - HOUR, received: 9, sent: 9 },
    { time: range.from + 30 * HOUR, received: 5, sent: 1 },
    { time: range.end, received: 9, sent: 9 },
  ], range);
  assert.deepEqual(bars.map((b) => [b.received, b.sent]), [[0, 0], [5, 1], [0, 0]]);
});

test("without byDay each point is one bar", () => {
  assert.deepEqual(logic.buckets([{ time: 100, received: 1, sent: 2 }], { step: 50 }), [{ start: 100, end: 150, received: 1, sent: 2 }]);
});

test("live points are merged by second and old ones dropped", () => {
  const point = (time, received) => ({ time, received, sent: 0 });
  const merged = logic.mergeLive([point(1000, 1), point(2000, 2)], [point(2000, 20), point(3000, 3)]);
  assert.deepEqual(merged.map((p) => [p.time, p.received]), [[1000, 1], [2000, 20], [3000, 3]]);
  assert.deepEqual(logic.mergeLive(merged, [point(1000 + logic.LIVE_WINDOW, 4)]).map((p) => p.time), [2000, 3000, 1000 + logic.LIVE_WINDOW]);
  assert.deepEqual(logic.mergeLive([], []), []);
});

test("live speeds are bits, uploads point down, and a pause is a gap", () => {
  const columns = logic.liveColumns([
    { time: 1000, received: 10, sent: 1 }, { time: 2000, received: 20, sent: 2 }, { time: 9000, received: 30, sent: 3 },
  ]);
  assert.deepEqual(columns, [[1, 2, 3, 9], [80, 160, null, 240], [-8, -16, null, -24]]);
});

test("busy apps keep their place through one quiet second, then leave", () => {
  const usage = (id, received) => ({ app: { id, name: id }, received, sent: 0 });
  let list = logic.rankLive([], [usage("big", 10_000), usage("small", 2_000)]);
  assert.deepEqual(list.map((a) => a.app.id), ["big", "small"]);
  list = logic.rankLive(list, [usage("small", 2_000)]);
  assert.deepEqual(list.map((a) => [a.app.id, a.received]), [["big", 0], ["small", 2_000]]);
  for (let i = 0; i < 60; i++) list = logic.rankLive(list, []);
  assert.deepEqual(list, []);
});

test("apps sort by each column, with names as the tie-break", () => {
  const usage = (name, received, sent) => ({ app: { id: name.toLowerCase(), name }, received, sent });
  const apps = [usage("beta", 5, 9), usage("App 10", 1, 1), usage("alpha", 5, 1), usage("App 2", 8, 0)];
  const order = (key, descending) => logic.sortApps(apps, key, descending).map((u) => u.app.name);
  assert.deepEqual(order("name", false), ["alpha", "App 2", "App 10", "beta"]);
  assert.deepEqual(order("name", true), ["beta", "App 10", "App 2", "alpha"]);
  assert.deepEqual(order("received", true), ["App 2", "alpha", "beta", "App 10"]);
  assert.deepEqual(order("sent", false), ["App 2", "alpha", "App 10", "beta"]);
  assert.deepEqual(order("total", true), ["beta", "App 2", "alpha", "App 10"]);
  assert.equal(apps[0].app.name, "beta", "the input must not change");
});

test("alerts are grouped by local day, newest first", () => {
  const at = (day, hour) => new Date(2026, 5, day, hour).getTime();
  const groups = logic.alertDays([
    { id: 1, time: at(1, 23) }, { id: 3, time: at(2, 1) }, { id: 4, time: at(2, 1) }, { id: 2, time: at(1, 2) },
  ]);
  assert.deepEqual(groups.map((g) => [g.day, g.alerts.map((a) => a.id)]), [[at(2, 0), [4, 3]], [at(1, 0), [1, 2]]]);
});

test("the value axis has room for both directions", () => {
  assert.deepEqual(logic.valueRange(0, 0, 100), [-25, 25]);
  const [low, high] = logic.valueRange(95, 3, 10);
  assert.ok(high >= 95 && high <= 100, `${high}`);
  assert.equal(low, -23.75);
  const [lowest, highest] = logic.valueRange(0, 1000, 10);
  assert.ok(lowest <= -1000);
  assert.equal(highest, 250);
  for (const value of [1, 9.9, 10, 123, 999, 1e9]) {
    assert.ok(logic.niceCeil(value) >= value * (1 - 1e-9) && logic.niceCeil(value) <= value * 1.5, `${value}`);
  }
});

test("time ticks are round, in range and not too many", () => {
  inZone("America/New_York", () => {
    const from = new Date(2026, 10, 1).getTime(); // 25 hours
    const end = new Date(2026, 10, 2).getTime();
    const hours = logic.timeTicks(from, end, "hour", 10).map((t) => new Date(t).getHours());
    assert.deepEqual(hours, [0, 3, 6, 9, 12, 15, 18, 21, 0]);
    const days = logic.timeTicks(new Date(2026, 9, 27).getTime(), new Date(2026, 10, 3).getTime(), "day", 8);
    assert.deepEqual(days.map((t) => new Date(t).getHours()), Array(8).fill(0));
  });
  const minutes = logic.timeTicks(30_000, 30_000 + 5 * MINUTE, "minute", 8);
  assert.deepEqual(minutes, [1, 2, 3, 4, 5].map((m) => m * MINUTE));
  assert.ok(logic.timeTicks(30_000, 30_000 + 5 * MINUTE, "minute", 3).length <= 3);
});

test("small graphs end at now and break at a pause", () => {
  const samples = [{ time: 0, value: 50 }, { time: 60_000, value: 100 }, { time: 61_000, value: 250 }, { time: 62_000, value: null }, { time: 100_000, value: 0 }];
  assert.equal(logic.sparkline(samples, 100_000, 100_000, 100), "M60.00 0.00L61.00 0.00M100.00 100.00");
  assert.equal(logic.sparkline([], 0, 1, 1), "");
});

test("after the clock was set back, points from the future do not stop the graph", () => {
  const point = (time, received) => ({ time, received, sent: 0 });
  const merged = logic.mergeLive([], [point(3_600_000, 9), point(5_000, 1), point(6_000, 2)], 6_500);
  assert.deepEqual(merged.map((p) => p.time), [5_000, 6_000]);
});

test("a reading is old only when several are missing", () => {
  assert.equal(logic.quietAfter(1_000), 10_000);
  assert.equal(logic.quietAfter(30_000), 90_000);
  assert.equal(logic.quietAfter(undefined), 10_000);
});

test("small graphs stay lines when readings come slowly", () => {
  const samples = [0, 15_000, 30_000].map((time) => ({ time, value: 50 }));
  const lines = (interval) => logic.sparkline(samples, 30_000, 120_000, 100, interval).split("L").length - 1;
  assert.equal(lines(15_000), 2);
  assert.equal(lines(1_000), 0);
});

test("the notice says what is wrong, also above old numbers", () => {
  const problem = (status) => logic.notice({ error: null, status }, "");
  assert.equal(problem({}), null);
  assert.match(problem({ problem: "Alerts are not being saved: disk full" }).title, /saved/);
  assert.match(problem({ problem: "no rights", notRecording: true }).title, /not being recorded/);

  const impostor = { error: new Error("another program uses the name of the background service"), status: null };
  for (const since of ["", "10:00:05"]) {
    const { detail } = logic.notice(impostor, since);
    assert.ok(detail.includes("another program uses the name"), detail);
    assert.equal(detail.includes("10:00:05"), since !== "");
  }
  const missing = { error: Object.assign(new Error("x"), { code: "not-installed" }), status: null };
  assert.match(logic.notice(missing, "").title, /not installed/);
});

test("the live list takes over a better name once it is known", () => {
  const usage = (name, received) => ({ app: { id: "x", name }, received, sent: 0 });
  let list = logic.rankLive([], [usage("msedgewebview2", 5_000)]);
  list = logic.rankLive(list, [usage("Microsoft Edge WebView2", 5_000)]);
  assert.equal(list[0].app.name, "Microsoft Edge WebView2");
  list = logic.rankLive(list, []); // a quiet second
  assert.equal(list[0].app.name, "Microsoft Edge WebView2");
});
