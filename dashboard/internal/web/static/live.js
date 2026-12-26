const $ = id => document.getElementById(id);
const time = {hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23"};
const date = new Intl.DateTimeFormat(undefined, {...time, month: "short", day: "numeric"});
const clock = new Intl.DateTimeFormat(undefined, {...time, fractionalSecondDigits: 3});
const main = document.querySelector("main"), ranges = [...$("windows").querySelectorAll("a")];
let timer, stream, pageHidden = false;

const leaseState = $("lease-state");
leaseState.hidden = false;
leaseState.onclick = event => {
  const choice = event.target.closest("button");
  if (!choice) return;
  for (const button of leaseState.children) button.setAttribute("aria-pressed", button === choice);
  filter($("leases"));
  $("leases").parentElement.scrollTop = 0;
};
function filter(table) {
  const key = table.dataset.filter, input = $(`${key}-filter`), query = input.value.trim().toLowerCase();
  const rows = table.querySelectorAll("[data-item]");
  const state = key === "lease" ? leaseState.querySelector("[aria-pressed=true]").dataset.state : "all";
  input.hidden = !rows.length && !input.value && document.activeElement !== input;
  let total = 0, hits = 0;
  for (const row of rows) {
    const included = state === "all" || row.dataset.state === state;
    row.hidden = !included || (query !== "" && !row.textContent.toLowerCase().includes(query));
    if (included) total++;
    if (!row.hidden) hits++;
  }
  table.tFoot.hidden = !rows.length || hits > 0;
  if (key === "lease") {
    const empty = table.tFoot.querySelector("td");
    empty.textContent = total ? "No matches" : state === "past" ? "No past leases" : empty.dataset.empty;
  }
  const count = $(`${key}-count`), text = !rows.length ? "" : query ? `${hits} / ${total}` : String(total);
  if (count.textContent !== text) count.textContent = text;
}
for (const table of document.querySelectorAll("[data-filter]")) $(`${table.dataset.filter}-filter`).oninput = () => filter($(table.id));

// Keep the viewport, search and selection outside the streamed tree. Apply
// the same local state to incoming markup before comparing the two trees.
const canvas = $("map-canvas"), search = $("map-filter"), toggleAll = $("map-toggle");
const clients = $("map-clients"), clear = $("map-clear"), details = $("map-details");
const expanded = new Map();
let initialMap = true;
let allOpen = false;
let selected = "", selectedPort = "";
search.hidden = clients.hidden = clear.hidden = false;

function showPorts(report, query, uplink) {
  const grid = report.querySelector(".port-grid");
  if (!grid) return false;
  grid.hidden = false;
  const buttons = [...grid.children], rows = [...report.querySelectorAll(".ports tbody tr")];
  let match = -1;
  for (const [i, row] of rows.entries()) {
    const hit = !!query && [...row.querySelectorAll("[data-search]")].some(field => field.textContent.toLowerCase().includes(query));
    buttons[i].classList.toggle("port-hit", hit);
    if (hit && match < 0) match = i;
  }
  const chosen = buttons.find(button => button.id === selectedPort) || buttons[match] ||
    buttons.find(button => button.id === uplink) || buttons.find(button => button.dataset.link === "Up") || buttons[0];
  for (const [i, button] of buttons.entries()) {
    button.setAttribute("aria-pressed", button === chosen);
    rows[i].hidden = button !== chosen;
  }
  return match >= 0;
}

function portRef(node, selector) {
  return node?.nextElementSibling.querySelector(selector)?.getAttribute("href").slice(1);
}

// Trace only the resolved parent and immediate children, not every MAC
// learned on the same trunk. Use the incoming fragment, not the old DOM.
function markPorts(tree, active, report) {
  const current = report?.querySelector(".port-grid [aria-pressed=true]")?.id;
  const linked = new Set();
  if (!current || current === portRef(active, ".link-local")) linked.add(portRef(active, ".link-parent"));
  if (current) {
    for (const child of tree.querySelectorAll(".station:has(.link-local) > .map-node")) {
      if (portRef(child, ".link-parent") === current) linked.add(portRef(child, ".link-local"));
    }
  }
  for (const tile of tree.querySelectorAll(".port-strip a")) {
    const port = tile.getAttribute("href").slice(1);
    if (port === current) tile.setAttribute("aria-current", "true");
    else tile.removeAttribute("aria-current");
    tile.toggleAttribute("data-linked", linked.has(port));
  }
}

function portTile(node, selector) {
  const id = portRef(node, selector);
  return id && $(`tile-${id}`);
}

// Measure in the drawing's own coordinate system. The SVG lives inside
// the camera, so pan, pinch and animated zoom never reroute individual wires.
function drawWires() {
  const svg = $("map-wires"), bounds = svg.getBoundingClientRect();
  if (!bounds.width || !bounds.height) return;
  const scale = bounds.width / svg.width.baseVal.value;
  const paths = [], inlets = new Map(), router = $("map-node-router").parentElement;
  const end = (element, edge) => {
    const r = element.getBoundingClientRect();
    return [(r.left + r.width / 2 - bounds.left) / scale, (r[edge] - bounds.top) / scale];
  };
  for (const fan of $("map-tree").querySelectorAll(".fan")) {
    if (!fan.getClientRects().length) continue;
    const gateway = fan.classList.contains("gateways");
    const stations = fan.querySelectorAll(":scope > li:not([hidden]) > .station");
    // Bend in the clear space above the tallest sibling label, or below
    // the labels for the reversed gateway fan. Never cut across another rate.
    const edge = [...stations].map(station => end(station.querySelector(".link-label") || station,
      gateway ? "bottom" : "top")[1]);
    const bend = gateway ? Math.max(...edge) : Math.min(...edge);
    for (const station of stations) {
      const source = portTile(station.firstElementChild, ".link-parent");
      const inlet = portTile(station.firstElementChild, ".link-local");
      const [sx, sy] = end(gateway ? station : source || fan.previousElementSibling, "bottom");
      const [tx, ty] = end(gateway ? router : inlet || station, "top");
      if (inlet) {
        const left = (station.getBoundingClientRect().left - bounds.left) / scale + station.clientLeft;
        inlets.set(station, Math.round(tx - left));
      }
      const top = gateway ? bend : sy, bottom = gateway ? ty : bend;
      const mid = (top + bottom) / 2;
      const path = document.createElementNS(svg.namespaceURI, "path");
      path.setAttribute("d", `M${sx} ${sy}V${top}C${sx} ${mid} ${tx} ${mid} ${tx} ${bottom}V${ty}`);
      path.classList.add("wire");
      const state = station.querySelector(".link-label")?.dataset.link;
      if (state === "Down" || station.querySelector(".caption.bad")) path.classList.add("down");
      if (state === "Associated") path.classList.add("wireless");
      else if (!source && !inlet && !gateway) path.classList.add("logical");
      if (station.parentElement.querySelector(".map-node[aria-pressed=true]") || source?.hasAttribute("aria-current")) {
        path.classList.add("active");
      }
      paths.push(path);
    }
  }
  // Keep the label beside the incoming wire, leaving the port visible.
  for (const [station, offset] of inlets) station.style.setProperty("--inlet", `${offset}px`);
  svg.replaceChildren(...paths);
}

function drawMap(tree) {
  const query = search.value.trim().toLowerCase();
  // Open busy sites on the backbone, not a viewport full of cropped leaves.
  // Search and directory links still reach every client.
  if (initialMap && Number(tree.dataset.devices) > 0) {
    initialMap = false;
    if (tree.querySelector(".switch, .access-point") && tree.querySelectorAll(".station.device").length > 8) {
      clients.setAttribute("aria-pressed", "false");
    }
  }
  const showClients = clients.getAttribute("aria-pressed") === "true";
  const toggles = tree.querySelectorAll(".branch-toggle"), ids = new Set(), omitted = new Set();
  for (const toggle of toggles) {
    const fan = toggle.parentElement.nextElementSibling;
    ids.add(toggle.id);
    // Keep infrastructure in view when previewing busy branches.
    if (!expanded.has(toggle.id)) expanded.set(toggle.id, fan.children.length > 5 ? null : true);
    const open = expanded.get(toggle.id);
    if (open === null) for (const row of [...fan.children].slice(2)) {
      if (row.firstElementChild.classList.contains("device")) omitted.add(row);
    }
    toggle.hidden = !!query || (!showClients && !fan.querySelector(":scope > li > .station:not(.device)"));
    fan.hidden = !query && open === false;
    toggle.setAttribute("aria-expanded", !!open);
  }
  for (const id of expanded.keys()) if (!ids.has(id)) expanded.delete(id);
  const visibleToggles = [...toggles].filter(toggle => !toggle.hidden);
  toggleAll.hidden = !visibleToggles.length;
  allOpen = visibleToggles.every(toggle => expanded.get(toggle.id));
  toggleAll.textContent = allOpen ? "Collapse all" : "Expand all";

  // Filter from the leaves up, retaining the path back to the router.
  const nodes = [...tree.querySelectorAll(".map-node")].reverse();
  const target = nodes.find(node => node.id === selected);
  const uplink = portRef(target, ".link-local");
  const reports = tree.closest("#topology").querySelectorAll(".device-report");
  const reportHits = new Set(), matches = field => field.textContent.toLowerCase().includes(query);
  for (const report of reports) {
    for (const list of report.querySelectorAll("details")) list.open = !!$(list.id)?.open;
    // Search identifiers, not changing counters or observation times.
    if (query && [...report.querySelectorAll("dd[data-search]")].some(matches)) reportHits.add(report.dataset.node);
    if (showPorts(report, query, uplink)) reportHits.add(report.dataset.node);
  }
  let hits = 0;
  for (const node of nodes) {
    const row = node.closest("li");
    const excluded = !showClients && node.parentElement.classList.contains("device");
    const hit = !!query && !excluded && (matches(node) || node.title.toLowerCase().includes(query) ||
      [...node.nextElementSibling.querySelectorAll(".node-path, .device-metrics > div:not(.rate-metric)")].some(matches) ||
      reportHits.has(node.id));
    if (hit) hits++;
    node.classList.toggle("hit", hit);
    if (row && !row.parentElement.classList.contains("gateways")) {
      // Fan out in physical port order without changing directory order.
      const port = portRef(node, ".link-parent");
      if (port) row.style.order = port.split("-").pop();
      // Preserve the last measured position through rate-only SSE frames.
      // Structural replacements are measured again after insertion.
      if (!tree.isConnected && portRef(node, ".link-local")) {
        const offset = $(node.id)?.parentElement.style.getPropertyValue("--inlet");
        if (offset) node.parentElement.style.setProperty("--inlet", offset);
      }
      row.hidden = excluded || (query ? !hit && !row.querySelector("li:not([hidden])") : omitted.has(row));
    }
  }
  tree.hidden = !!query && !hits;
  const result = query ? `${hits} ${hits === 1 ? "match" : "matches"}` : "";
  if ($("map-hits").textContent !== result) $("map-hits").textContent = result;
  $("map-empty").hidden = !tree.hidden;
  $("map-fit").disabled = tree.hidden;
  const active = target && !tree.hidden && !target.closest("li[hidden], .fan[hidden]") ? target : null;
  for (const node of nodes) node.setAttribute("aria-pressed", node === active);
  for (const report of reports) report.hidden = report.dataset.node !== active?.id;
  markPorts(tree, active, [...reports].find(report => !report.hidden));
  details.hidden = !active;
  const facts = $("map-facts");
  if (active) {
    const next = facts.cloneNode(false);
    next.append(...active.nextElementSibling.cloneNode(true).children);
    for (const link of next.querySelectorAll("a")) {
      link.id = link.hash.startsWith("#map-node-") ? "map-parent" : `inspect-${link.hash.slice(1)}`;
    }
    if (!facts.isEqualNode(next)) facts.replaceChildren(...next.childNodes);
    const address = field => field.textContent.split("/")[0].toLowerCase();
    const known = [...facts.querySelectorAll("dd[data-search]")].map(address);
    for (const report of reports) if (!report.hidden) {
      for (const field of report.querySelectorAll("[data-address]")) field.parentElement.hidden = known.includes(address(field));
    }
    if (details.dataset.node !== active.id) details.scrollTop = 0;
    details.dataset.node = active.id;
  } else {
    facts.replaceChildren();
    delete details.dataset.node;
  }
  if (tree.isConnected) drawWires();
}
function refreshTree(recenter = true) {
  drawMap($("map-tree"));
  if (details.hidden && selected) {
    selected = selectedPort = "";
    history.replaceState(null, "", "#topology");
  }
  if (recenter) frameTree();
}
search.oninput = () => {
  if (search.value.trim()) clients.setAttribute("aria-pressed", "true");
  refreshTree();
};
search.onkeydown = event => {
  if (event.key === "Enter" && !event.isComposing) canvas.querySelector(".hit")?.click();
};
clients.onclick = () => {
  clients.setAttribute("aria-pressed", clients.getAttribute("aria-pressed") !== "true");
  refreshTree();
};
toggleAll.onclick = () => {
  for (const id of expanded.keys()) expanded.set(id, !allOpen);
  refreshTree();
};
canvas.onclick = event => {
  if (dragged && event.detail) {
    event.preventDefault();
    return;
  }
  const button = event.target.closest("button") || event.target.closest(".link-label")?.parentElement.querySelector(".map-node");
  if (!button) return;
  if (!expanded.has(button.id)) return navigate(selected === button.id ? "topology" : button.id);
  const before = button.getBoundingClientRect();
  expanded.set(button.id, !expanded.get(button.id));
  refreshTree(false);
  const after = button.getBoundingClientRect();
  pan(before.left - after.left, before.top - after.top);
};

// The camera lives outside the streamed tree. Its origin is the top left of
// the viewport, in CSS pixels. No input depends on native scroll extents.
const layer = $("map-layer"), zoomOut = $("map-zoom-out"), zoomIn = $("map-zoom-in");
const tools = $("map-tools"), fit = $("map-fit"), reset = $("map-reset");
const clamp = (n, low, high) => Math.min(high, Math.max(low, n));
let x = 0, y = 0, zoom = 1, mode = "initial";
let width = 0, height = 0;
let motion;
tools.hidden = false;
function paint(left, top, scale) {
  motion?.cancel();
  // Leave enough of the drawing within reach to recover from a long drag.
  const limit = (pos, size, view) => {
    const edge = Math.min(96, size / 2, view / 3);
    return clamp(pos, edge - size, view - edge);
  };
  x = limit(left, layer.offsetWidth * scale, width);
  y = limit(top, layer.offsetHeight * scale, height);
  zoom = scale;
  layer.style.transform = `translate(${x}px, ${y}px) scale(${zoom})`;
  canvas.style.setProperty("--grid-x", `${x}px`);
  canvas.style.setProperty("--grid-y", `${y}px`);
  zoomOut.disabled = zoom <= .1;
  zoomIn.disabled = zoom >= 4;
  const label = `${Math.max(1, Math.round(zoom * 100))}%`;
  if (reset.textContent !== label) reset.textContent = label;
}
function pan(dx, dy) {
  mode = "free";
  paint(x + dx, y + dy, zoom);
}
function magnify(factor, cx = width / 2, cy = height / 2, dx = 0, dy = 0) {
  // Keep the point under the cursor (or the moving pinch midpoint) fixed.
  const scale = clamp(zoom * factor, Math.min(.1, zoom), 4);
  mode = "free";
  paint(cx + dx - (cx - x) * scale / zoom, cy + dy - (cy - y) * scale / zoom, scale);
}
function resizeMap() {
  if (!canvas.clientWidth || !layer.offsetWidth) return;
  const w = canvas.clientWidth;
  const h = Math.max(1, Math.min(canvas.clientHeight, tools.getBoundingClientRect().top - canvas.getBoundingClientRect().top - 8));
  const dx = (w - width) / 2, dy = (h - height) / 2;
  width = w;
  height = h;
  if (mode === "free") {
    paint(x + dx, y + dy, zoom);
    // Rotation or docking the inspector can push the selection off-screen.
    if (dx || dy) keepVisible($(selected), zoom);
  } else frameTree(mode);
}
function cameraTarget(node, scale) {
  if (!node.matches(".map-node")) return node;
  const station = node.parentElement;
  if (station.offsetWidth * scale <= width) return station;
  // On narrow screens prioritise the selected port over the nameplate.
  return station.querySelector(".port-strip [aria-current]") || node;
}
function centerOn(node, scale) {
  node = cameraTarget(node, scale);
  const r = node.getBoundingClientRect(), view = canvas.getBoundingClientRect();
  // Keep the upstream path in view rather than centering a leaf beside
  // half an empty screen. Only pan as far as the tree's edge.
  const place = (point, extent, size) => {
    const spare = size - extent * scale;
    return spare >= 0 ? spare / 2 : clamp(size / 2 - point * scale / zoom, spare - 8, 8);
  };
  mode = "free";
  paint(place(r.left + r.width / 2 - view.left - x, layer.offsetWidth, width),
    place(r.top + r.height / 2 - view.top - y, layer.offsetHeight, height), scale);
}
function keepVisible(node, scale) {
  if (!node?.getClientRects().length) return;
  node = cameraTarget(node, scale);
  const r = node.getBoundingClientRect(), view = canvas.getBoundingClientRect();
  if (r.left < view.left || r.right > view.right || r.top < view.top || r.bottom > view.top + height) {
    centerOn(node, scale);
  }
}
canvas.addEventListener("focusin", event => {
  if (event.target.matches("button:focus-visible, a:focus-visible")) keepVisible(event.target, Math.max(.85, zoom));
});
function frameTree(view = "initial") {
  if (!width || !layer.offsetWidth) return;
  const scale = Math.min(1, Math.max(1, width - 32) / layer.offsetWidth, Math.max(1, height - 32) / layer.offsetHeight);
  const target = $(selected) || canvas.querySelector(".hit");
  if (view !== "fit" && target) {
    centerOn(target, view === "reset" ? 1 : clamp(scale, .8, 1));
  } else {
    // Keep the gateway end in view on short screens. Fit is the only
    // command that deliberately scales text below a readable size.
    const z = view === "reset" ? 1 : view === "fit" ? scale : Math.max(.75, scale);
    const left = (width - layer.offsetWidth * z) / 2;
    mode = view === "reset" ? "free" : view;
    const top = (height - layer.offsetHeight * z) / 2;
    paint(left, view === "fit" ? top : Math.max(8, top), z);
  }
}
// Ease discrete commands only. Direct manipulation must track the pointer.
function moveTo(command) {
  const from = getComputedStyle(layer).transform;
  command();
  if (from !== "none" && !matchMedia("(prefers-reduced-motion: reduce)").matches) {
    motion = layer.animate([{transform: from}, {transform: layer.style.transform}], {duration: 160, easing: "ease-out"});
  }
}
zoomOut.onclick = () => moveTo(() => magnify(.8));
zoomIn.onclick = () => moveTo(() => magnify(1.25));
reset.onclick = () => moveTo(() => frameTree("reset"));
fit.onclick = () => moveTo(() => frameTree("fit"));
const mapSize = new ResizeObserver(() => {
  resizeMap();
  drawWires();
});
for (const el of [canvas, layer, tools]) mapSize.observe(el);

const dialog = $("map-dialog"), maximize = $("map-maximize"), topology = $("topology");
function placeMap(full) {
  if (full) dialog.append(topology);
  else dialog.before(topology);
  maximize.title = full ? "Restore map" : "Maximize map";
  maximize.setAttribute("aria-label", maximize.title);
  maximize.querySelector("path").setAttribute("d", full
    ? "M20 10h-6V4m0 6 6-6M10 20v-6H4m6 0-6 6"
    : "M14 4h6v6m0-6-6 6M4 14v6h6m-6 0 6-6");
  maximize.focus({preventScroll: true});
  resizeMap();
}
maximize.onclick = () => {
  if (dialog.open) return dialog.close();
  dialog.showModal();
  placeMap(true);
};
dialog.onclose = () => placeMap(false);

// All links are ordinary in-page anchors without JS. With JS, keep each
// workspace mounted so switching views never resets its controls or scroll.
const workspaces = [...main.querySelectorAll("[data-workspace]")], positions = new Map();
let workspace;
history.scrollRestoration = "manual";
function route() {
  const hash = location.hash.slice(1), target = $(hash);
  const port = target?.closest(".port-grid") && target;
  const node = port ? $(port.closest(".device-report").dataset.node) : target?.closest(".map-node");
  const page = target?.closest("[data-workspace]") ||
    (hash.startsWith("map-node-") || hash.startsWith("port-") ? topology : $("overview"));
  const switching = page !== workspace;
  if (switching && workspace) positions.set(workspace, scrollY);
  if (page !== topology && dialog.open) dialog.close();
  workspace = page;
  for (const view of workspaces) view.hidden = view !== page;
  for (const link of document.querySelectorAll("nav a")) {
    if (link.hash === "#" + page.id) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  if (page === topology) {
    const changed = selected !== (node?.id || "");
    selected = node?.id || "";
    selectedPort = port?.id || "";
    if (node) {
      if (switching || node.closest("[hidden]")) search.value = "";
      if (node.parentElement.classList.contains("device")) clients.setAttribute("aria-pressed", "true");
      for (let fan = node.closest(".fan"); fan; fan = fan.parentElement.closest(".fan")) {
        const toggle = fan.previousElementSibling?.querySelector(".branch-toggle");
        if (toggle) expanded.set(toggle.id, true);
      }
    }
    drawMap($("map-tree"));
    resizeMap();
    if (node && (changed || switching)) centerOn(node, Math.max(.85, zoom));
    if (node && !port && changed) node.focus({preventScroll: true});
    if (port) {
      keepVisible($(`tile-${port.id}`), zoom);
      revealPort(port);
    }
  } else if (selected) {
    selected = selectedPort = "";
    drawMap($("map-tree"));
  }
  if (switching) scrollTo(0, positions.get(page) || 0);
  if (target && page !== topology && target !== page) target.scrollIntoView({block: "start"});
}
function navigate(id) {
  if (location.hash !== "#" + id) history.pushState(null, "", "#" + id);
  route();
}
document.addEventListener("click", event => {
  const link = event.target.closest('a[href^="#"]');
  if (!link || event.defaultPrevented || event.button || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  navigate(link.hash.slice(1));
});
details.onclick = event => {
  const port = event.target.closest(".port-grid button");
  if (port) navigate(port.id);
};
clear.onclick = () => {
  const node = $(selected);
  navigate("topology");
  node?.focus({preventScroll: true});
};
addEventListener("hashchange", route);
function revealPort(port) {
  const box = port.getBoundingClientRect(), view = details.getBoundingClientRect();
  if (box.top < view.top + details.querySelector(".inspector-head").offsetHeight || box.bottom > view.bottom) {
    details.scrollTop += box.top - view.top - view.height / 3;
  }
}
// The browser scrolls to the URL fragment after the initial render.
// Keep that jump inside the drawing or inspector, not the whole page.
addEventListener("load", () => requestAnimationFrame(() => {
  if (workspace !== topology || !selected) return;
  scrollTo(0, 0);
  resizeMap();
  const port = $(selectedPort);
  if (port) revealPort(port);
}));

canvas.addEventListener("wheel", event => {
  event.preventDefault();
  if (!layer.offsetWidth) return;
  const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? height : 1;
  const dx = event.deltaX * unit, dy = event.deltaY * unit;
  if (event.shiftKey || Math.abs(dx) > Math.abs(dy)) {
    pan(-(dx || dy), dx ? -dy : 0);
    return;
  }
  const r = canvas.getBoundingClientRect();
  const gain = event.ctrlKey ? .009 : .002;
  magnify(Math.exp(clamp(-dy * gain, -.55, .55)), event.clientX - r.left, event.clientY - r.top);
}, {passive: false});
canvas.ondblclick = event => {
  if (event.target.closest("button, a, .link-label") || !layer.offsetWidth) return;
  const r = canvas.getBoundingClientRect();
  magnify(event.shiftKey ? .5 : 2, event.clientX - r.left, event.clientY - r.top);
};

// Capture on the pressed element so a tap still activates its button.
// Once past the drag threshold, the canvas owns the rest of the gesture.
const pointers = new Map();
let dragged = false;
canvas.ondragstart = event => event.preventDefault();
canvas.onpointerdown = event => {
  if (event.button > 1 || pointers.size >= 2 || !layer.offsetWidth) return;
  if (event.button === 1) event.preventDefault();
  dragged = pointers.size > 0;
  pointers.set(event.pointerId, event);
  event.target.setPointerCapture(event.pointerId);
};
canvas.onpointermove = event => {
  const prev = pointers.get(event.pointerId);
  if (!prev) return;
  const dx = event.clientX - prev.clientX, dy = event.clientY - prev.clientY;
  if (!dragged && Math.hypot(dx, dy) < 5) return;
  dragged = true;
  canvas.classList.add("dragging");
  canvas.setPointerCapture(event.pointerId);
  pointers.set(event.pointerId, event);
  if (pointers.size === 1) return pan(dx, dy);
  const other = [...pointers.values()].find(p => p !== event);
  const distance = p => Math.max(1, Math.hypot(p.clientX - other.clientX, p.clientY - other.clientY));
  const r = canvas.getBoundingClientRect();
  magnify(distance(event) / distance(prev), (prev.clientX + other.clientX) / 2 - r.left,
    (prev.clientY + other.clientY) / 2 - r.top, dx / 2, dy / 2);
};
canvas.onpointerup = canvas.onpointercancel = canvas.onlostpointercapture = event => {
  if (event.type === "lostpointercapture" && event.target !== canvas) return;
  pointers.delete(event.pointerId);
  if (!pointers.size) canvas.classList.remove("dragging");
};

// Keys act on the active workspace, including immediately after opening it.
// Leave editing, inspector scrolling and browser shortcuts alone.
addEventListener("keydown", event => {
  if (workspace !== topology || event.defaultPrevented || event.isComposing ||
      event.ctrlKey || event.metaKey || event.altKey || $("map-help")?.matches(":popover-open") ||
      event.target.closest("input, textarea, select, [contenteditable]")) return;
  if (event.key === "Escape" && !dialog.open && !details.hidden) return clear.click();
  const key = event.key.toLowerCase(), step = event.shiftKey ? 160 : 64;
  if (details.contains(event.target) && (key.startsWith("arrow") || key === "home")) return;
  if (key === "/") {
    search.focus();
    search.select();
  } else if (!layer.offsetWidth) return;
  else if (key === "arrowleft" || key === "a") pan(step, 0);
  else if (key === "arrowright" || key === "d") pan(-step, 0);
  else if (key === "arrowup" || key === "w") pan(0, step);
  else if (key === "arrowdown" || key === "s") pan(0, -step);
  else if (key === "+" || key === "=") zoomIn.click();
  else if (key === "-" || key === "_") zoomOut.click();
  else if (key === "f") fit.click();
  else if (key === "0" || key === "home") reset.click();
  else return;
  event.preventDefault();
});

// Keep the focus target and cursor outside the live fragment. Hover follows
// the pointer; keyboard navigation holds the chosen sample as time advances.
function inspector(chart) {
  const cursor = chart.querySelector(".cursor"), label = cursor.querySelector(".readout");
  const guide = cursor.querySelector("line"), dot = cursor.querySelector("circle");
  let samples, index, aim;
  chart.setAttribute("role", "slider");
  chart.setAttribute("aria-valuemin", "0");

  function show(i) {
    if (!samples.length) return;
    index = Math.max(0, Math.min(i, samples.length - 1));
    const point = samples[index], x = point.cx.baseVal.value / 6, y = point.cy.baseVal.value / 1.6;
    for (const key of ["x1", "x2"]) guide.setAttribute(key, `${x}%`);
    dot.setAttribute("cx", `${x}%`);
    dot.setAttribute("cy", `${y}%`);
    label.classList.toggle("left", x > 50);
    label.classList.toggle("below", y < 50);
    label.textContent = `${clock.format(Date.parse(point.dataset.time))}\n${point.dataset.rate}`;
    chart.setAttribute("aria-valuenow", index);
    chart.setAttribute("aria-valuetext", label.textContent);
    cursor.hidden = false;
  }
  function nearest() {
    let best = 0;
    for (const [i, point] of samples.entries()) {
      if (Math.abs(point.cx.baseVal.value - aim) < Math.abs(samples[best].cx.baseVal.value - aim)) best = i;
    }
    show(best);
  }
  function hide() {
    aim = undefined;
    cursor.hidden = true;
  }
  chart.onpointerdown = chart.onpointermove = event => {
    const bounds = chart.getBoundingClientRect();
    aim = (event.clientX - bounds.left) * 600 / bounds.width;
    nearest();
  };
  chart.onpointerleave = event => { if (event.pointerType !== "touch") hide(); };
  chart.onfocus = () => { if (cursor.hidden) show(samples.length - 1); };
  chart.onblur = hide;
  chart.onkeydown = event => {
    if (event.key === "Escape") return hide();
    const next = {ArrowLeft: index - 1, ArrowDown: index - 1, ArrowRight: index + 1,
      ArrowUp: index + 1, Home: 0, End: samples.length - 1}[event.key];
    if (next === undefined) return;
    event.preventDefault();
    aim = undefined;
    show(next);
  };
  return () => {
    const pinned = samples?.[index]?.dataset.time;
    samples = [...chart.querySelectorAll(".samples circle")];
    chart.tabIndex = samples.length ? 0 : -1;
    chart.setAttribute("aria-valuemax", Math.max(0, samples.length - 1));
    if (!samples.length) hide();
    if (cursor.hidden) {
      index = Math.max(0, samples.length - 1);
      chart.setAttribute("aria-valuenow", index);
      chart.setAttribute("aria-valuetext", samples[index]?.dataset.rate ?? "No samples yet");
    } else if (aim !== undefined) nearest();
    else show(samples.findIndex(point => point.dataset.time >= pinned));
  };
}
const inspectors = [...document.querySelectorAll(".timeline")].map(inspector);

function connection(label, message = "") {
  $("connection").textContent = label;
  $("connection").className = message ? "state warn" : label === "Live" ? "state good" : "state";
  $("notice").hidden = !message;
  if ($("message").textContent !== message) $("message").textContent = message;
}
function expectUpdate() {
  clearTimeout(timer);
  timer = setTimeout(() => connection("Stale", main.hidden ? "Waiting for router status." : "No new snapshots. Showing last known values."), 5000);
}
function update(root, timestamp) {
  for (const t of root.querySelectorAll("time")) t.textContent = date.format(Date.parse(t.dateTime));
  for (const n of root.querySelectorAll("data")) n.textContent = BigInt(n.value).toLocaleString();
  for (const table of root.querySelectorAll("[data-filter]")) filter(table);
  const first = root === document || main.hidden;
  const focus = document.activeElement.id;
  drawMap(root.querySelector("#map-tree"));
  for (const part of root.querySelectorAll("[data-live]")) {
    const old = $(part.id);
    if (part.id === "map-tree" && old !== part) {
      // Keep focus and pointer capture on the same DOM nodes during rate
      // updates. Only structural changes should replace the entire tree.
      for (const rate of part.querySelectorAll(".link-rate")) {
        const station = rate.closest(".station");
        const live = $(station.firstElementChild.id)?.parentElement;
        if (!live) continue;
        const fields = ".link-rate, .rate-metric";
        const current = live.querySelectorAll(fields), next = station.querySelectorAll(fields);
        for (const [i, field] of current.entries()) {
          if (next[i] && !field.isEqualNode(next[i])) field.replaceWith(next[i].cloneNode(true));
        }
      }
      if (pointers.size) continue;
    }
    if (!old.isEqualNode(part)) {
      old.replaceWith(part);
      if (part.id === "map-tree") drawWires();
    }
  }
  if (focus && document.activeElement.id !== focus) ($(focus) || workspace)?.focus({preventScroll: true});
  for (const refresh of inspectors) refresh();
  if (!timestamp) return;
  main.hidden = false;
  if (first) route();
  if (root === document) return;
  expectUpdate();
  const age = Date.now() / 1000 - timestamp;
  if (age > 15) connection("Stale", "Snapshot is over 15 seconds old. Showing last known values.");
  else if (age < -15) connection("Clock skew", "Snapshot is in the future. Check the router and device clocks.");
  else connection("Live");
}
$("local-time").hidden = false;
document.body.classList.add("console");
update(document, Number($("updated").dataset.timestamp));

function subscribe() {
  if (pageHidden || document.hidden) {
    stream?.close();
    stream = null;
    clearTimeout(timer);
    connection("Paused");
    return;
  }
  const id = new URLSearchParams(location.search).get("window");
  const choice = ranges.find(link => link.dataset.window === id) ?? ranges[0];
  const url = `/events${choice.search}`;
  if (stream && new URL(stream.url).search === choice.search && stream.readyState !== EventSource.CLOSED) return;
  stream?.close();
  connection("Connecting");
  expectUpdate();
  const source = stream = new EventSource(url);
  source.onerror = () => {
    if (source !== stream) return;
    clearTimeout(timer);
    if (source.readyState === EventSource.CLOSED) {
      if (dialog.open) dialog.close();
      main.hidden = true;
      connection("Stream closed", "Reload to reconnect or sign in.");
    } else connection("Reconnecting", main.hidden ? "Waiting for router status." : "Updates interrupted. Showing last known values.");
  };
  source.onmessage = event => {
    if (source !== stream) return;
    try {
      const { timestamp, html, window } = JSON.parse(event.data), next = document.createElement("template");
      if (window !== choice.dataset.window || !Number.isFinite(timestamp)) throw new Error();
      next.innerHTML = html;
      if (!next.content.querySelector("#node")?.textContent) throw new Error();
      update(next.content, timestamp);
      for (const link of ranges) link.removeAttribute("aria-current");
      choice.setAttribute("aria-current", "true");
    } catch { connection("Data error", "Invalid snapshot. Waiting for the next update."); }
  };
}
for (const link of ranges) link.onclick = event => {
  if (event.button || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  if (link.search !== location.search) history.pushState(null, "", link.search + location.hash);
  subscribe();
};
addEventListener("popstate", subscribe);
document.addEventListener("visibilitychange", subscribe);
addEventListener("pagehide", () => {
  pageHidden = true;
  subscribe();
});
addEventListener("pageshow", () => {
  pageHidden = false;
  subscribe();
});
subscribe();
