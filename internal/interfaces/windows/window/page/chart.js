"use strict";

// element creates an element. Names and paths come from other programs, so text
// is only ever set as text.
function element(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

const AXIS_WIDTH = 68;
const LABEL_HEIGHT = 22;

// TrafficChart draws downloads above the line and uploads below it, so the two
// can be told apart without colour.
class TrafficChart {
  #box;
  #plot = null;
  #data = null;
  #tip = null;

  // name is what a screen reader calls the graph.
  constructor(box, name) {
    this.#box = box;
    box.tabIndex = 0;
    box.setAttribute("role", "group");
    box.setAttribute("aria-label", `${name}. Use the left and right arrow keys to read values.`);
    box.addEventListener("keydown", (event) => this.#onKey(event));
    box.addEventListener("blur", () => this.#plot?.setCursor({ left: -10, top: -10 }));
    new ResizeObserver(() => this.#fit()).observe(box);
    // The canvas does not follow the page's colours by itself.
    matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => this.#build());
  }

  // show draws the graph. data has:
  //   columns   times in seconds, downloads, and uploads as negative numbers
  //   labels    names of the two directions
  //   from, end the time shown, in milliseconds
  //   bars      bars instead of lines
  //   smallest  the least the value axis reaches
  //   value     (number, short) => text
  //   when      (index) => text for the time of one point
  //   ticks     (most) => times for the axis, in milliseconds
  //   tick      (time) => text for one of them
  show(data) {
    const rebuild = !this.#plot || this.#data.bars !== data.bars;
    this.#data = data;
    if (rebuild) this.#build();
    else this.#plot.setData(data.columns);
  }

  #fit() {
    const { clientWidth: width, clientHeight: height } = this.#box;
    if (!width || !height || !this.#data) return;
    if (this.#plot) this.#plot.setSize({ width, height });
    else this.#build();
  }

  #build() {
    this.#plot?.destroy();
    this.#plot = null;
    const { clientWidth: width, clientHeight: height } = this.#box;
    if (!width || !height || !this.#data) return; // #fit tries again once it shows

    const style = getComputedStyle(this.#box);
    const color = (name) => style.getPropertyValue(name).trim();
    const font = `12px ${style.fontFamily}`;
    const { bars, labels } = this.#data; // the labels only differ with bars
    const series = (name) => ({
      stroke: color(name),
      fill: color(name) + (bars ? "" : "26"), // a light wash under a line
      width: bars ? 0 : 2,
      fillTo: 0,
      paths: bars ? uPlot.paths.bars({ size: [0.7, 24], radius: [0.15, 0] }) : undefined,
      points: { show: false },
    });

    this.#tip = element("div", "tip");
    this.#tip.hidden = true;
    this.#plot = new uPlot({
      width,
      height,
      padding: [8, 12, 0, 0],
      legend: { show: false },
      cursor: {
        y: false,
        drag: { x: false, y: false },
        points: {
          show: !bars,
          size: 9,
          width: 2,
          stroke: () => color("--surface"),
          fill: (u, i) => color(i === 1 ? "--down" : "--up"),
        },
      },
      scales: {
        x: { time: false, range: () => [this.#data.from / 1000, this.#data.end / 1000] },
        y: { range: () => this.#valueRange() },
      },
      axes: [
        {
          stroke: color("--ink-2"),
          font,
          size: 28,
          gap: 4,
          grid: { show: false },
          ticks: { stroke: color("--axis"), width: 1, size: 5 },
          splits: (u) => this.#ticks(u.width - AXIS_WIDTH),
          values: (u, splits) => splits.map((time) => this.#data.tick(time * 1000)),
        },
        {
          stroke: color("--ink-2"),
          font,
          size: AXIS_WIDTH,
          gap: 8,
          space: 44,
          grid: { stroke: color("--line"), width: 1 },
          ticks: { show: false },
          values: (u, splits) => splits.map((value) => (value === 0 ? "0" : this.#data.value(Math.abs(value), true))),
        },
      ],
      series: [{}, series("--down"), series("--up")],
      hooks: {
        draw: [(u) => {
          u.ctx.fillStyle = color("--axis");
          u.ctx.fillRect(u.bbox.left, Math.round(u.valToPos(0, "y", true)), u.bbox.width, Math.round(devicePixelRatio) || 1);
        }],
        setCursor: [(u) => this.#showTip(u)],
      },
    }, this.#data.columns, this.#box);
    this.#plot.over.append(element("div", "side down", labels[0]), element("div", "side up", labels[1]), this.#tip);
  }

  // #ticks returns the times to name, in seconds. A name too close to the right
  // edge would be cut off.
  #ticks(width) {
    const { from, end, ticks } = this.#data;
    const last = end - ((end - from) * 20) / width;
    return ticks.call(this.#data, Math.max(2, Math.floor(width / 64))).filter((time) => time <= last).map((time) => time / 1000);
  }

  #valueRange() {
    const [, down, up] = this.#data.columns;
    const largest = (values) => values.reduce((most, value) => Math.max(most, Math.abs(value ?? 0)), 0);
    const [low, high] = logic.valueRange(largest(down), largest(up), this.#data.smallest);
    // Leaves room at both ends for the names of the two directions.
    const room = ((high - low) * LABEL_HEIGHT) / Math.max(LABEL_HEIGHT * 4, this.#box.clientHeight - LABEL_HEIGHT * 4);
    return [low - room, high + room];
  }

  #showTip(u) {
    const index = u.cursor.idx;
    const down = index == null ? null : u.data[1][index];
    this.#tip.hidden = down == null || u.cursor.left < 0;
    if (this.#tip.hidden) return;

    const row = (kind, value, label) => {
      const line = element("div", `row ${kind}`);
      line.append(element("b", "", this.#data.value(Math.abs(value))), element("span", "", this.#data.labels[label]));
      return line;
    };
    this.#tip.replaceChildren(
      element("div", "when", this.#data.when(index)),
      row("down", down, 0),
      row("up", u.data[2][index], 1),
    );
    const x = u.valToPos(u.data[0][index], "x");
    const width = this.#tip.offsetWidth;
    this.#tip.style.left = `${x + 12 + width <= u.over.clientWidth ? x + 12 : Math.max(0, x - 12 - width)}px`;
  }

  #onKey(event) {
    const u = this.#plot;
    const last = u ? u.data[0].length - 1 : -1;
    if (last < 0) return;
    const shown = u.cursor.left >= 0 ? u.cursor.idx : null;
    const index = {
      ArrowLeft: Math.max(0, (shown ?? last + 1) - 1),
      ArrowRight: Math.min(last, (shown ?? -1) + 1),
      Home: 0,
      End: last,
    }[event.key];
    if (index === undefined) return;
    event.preventDefault();
    u.setCursor({ left: u.valToPos(u.data[0][index], "x"), top: 0 });
    const down = u.data[1][index];
    document.getElementById("announcer").textContent = down == null ? "No data" :
      `${this.#data.when(index)}: ${this.#data.labels[0]} ${this.#data.value(down)}, ${this.#data.labels[1]} ${this.#data.value(-u.data[2][index])}`;
  }
}
