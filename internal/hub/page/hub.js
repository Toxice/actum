"use strict";
// The page of Actum. Words from others only ever go in as text.

const LOGIN = "actum-login", LOGIN_ID = "actum-login-id", OFFERED = "actum-icon-offered";
const $ = id => document.getElementById(id);
const busy = new Set(), offers = new Map();
const dialogs = ["invite", "made", "connect", "confirm", "change", "remove", "logins", "github-send"].map(n => $(n + "-dialog"));
let state = null, shown = "", timer, asking = false, again = false, focusWire = "";

// h makes an element. A string child is text, never markup.
function h(tag, attrs, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) if (v !== false && v != null) e.setAttribute(k, v === true ? "" : v);
  e.append(...children.filter(c => c || c === 0));
  return e;
}
const theirs = (text, tag = "span", attrs = {}) => h(tag, { dir: "auto", ...attrs }, text);
const pretty = name => /^[a-z][a-z0-9_]*$/.test(name) ? name[0].toUpperCase() + name.slice(1).replace(/_/g, " ").trimEnd() : name;
const soft = (text, cls = "") => h("p", { class: "small soft " + cls }, text);

function icon(name) {
  const ns = "http://www.w3.org/2000/svg", svg = document.createElementNS(ns, "svg"), use = document.createElementNS(ns, "use");
  svg.setAttribute("class", "i");
  svg.setAttribute("aria-hidden", "true");
  use.setAttribute("href", "#" + name);
  svg.append(use);
  return svg;
}

// button: key finds it again after a redraw, and keeps it off while its request runs.
function button(label, key, onClick, { cls, iconName, name } = {}) {
  const b = h("button", { type: "button", class: cls, "data-f": key, "aria-label": name, "aria-disabled": busy.has(key) && "true" }, iconName && icon(iconName), label);
  b.onclick = () => busy.has(key) || onClick(b);
  return b;
}

function ago(iso) {
  const s = (Date.now() - new Date(iso)) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return Math.floor(s / 60) + " min ago";
  if (s < 86400) return Math.floor(s / 3600) + " h ago";
  return s < 172800 ? "yesterday" : Math.floor(s / 86400) + " days ago";
}
const clock = d => d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
const when = d => d.toDateString() === new Date().toDateString() ? clock(d) : d.toLocaleDateString("en-GB", { day: "numeric", month: "short" });

/* asking the hub */

async function api(method, path, body) {
  const login = localStorage.getItem(LOGIN);
  const headers = {};
  if (login) headers["X-Actum-Login"] = login;
  if (body) headers["Content-Type"] = "application/json";
  let res, data;
  try {
    res = await fetch(path, { method, headers, body: body && JSON.stringify(body), signal: AbortSignal.timeout(path === "/api/state" ? 10000 : 50000) });
    data = await res.json();
  } catch {
    throw { offline: true, message: "Actum does not answer.", fix: "Start it with its icon, then try again." };
  }
  // an old answer must not sign out a login that came after it
  if (res.status === 401 && login === localStorage.getItem(LOGIN)) signOut();
  if (!res.ok) throw data.error;
  return data;
}

// sentence: the hub's errors are parts of a line in a terminal, without a capital or a full stop
const sentence = s => s && s[0].toUpperCase() + s.slice(1) + (/[.!?]$/.test(s) ? "" : ".");

function showError(box, e) {
  const to = box.querySelector(":scope > .text") || box;
  to.replaceChildren(...e ? [theirs(sentence(e.message)), " ", theirs(sentence(e.fix || ""))] : []);
  box.hidden = !e;
}

async function poll() {
  clearTimeout(timer);
  if (asking) { again = true; return; }
  asking = true;
  try {
    state = await api("GET", "/api/state");
    view("hub");
    render();
    askOffers();
  } catch (e) {
    if (e.offline) view("off");
    else if (e.code !== "unauthorized") { view("hub"); showError($("alert"), e); }
  }
  asking = false;
  if (again) { again = false; poll(); } else if (!document.hidden && shown !== "signedout") timer = setTimeout(poll, 2000);
}

function view(v) {
  if (shown === v) return;
  shown = v;
  for (const id of ["hub", "signedout", "off"]) $(id).hidden = id !== v;
  if (v !== "hub") document.title = "Actum";
  draw();
}

// act runs what a button on the page asks for; its error goes above the board.
async function act(key, run) {
  busy.add(key);
  render();
  try {
    await run();
    showError($("alert"), null);
  } catch (e) {
    if (e.code !== "unauthorized") showError($("alert"), e);
  }
  busy.delete(key);
  render();
  poll();
}

// submit runs what a dialog asks for; its error stays in the dialog, or above the board once that is closed.
async function submit(dialog, b, run) {
  if (b.getAttribute("aria-disabled") === "true") return;
  const box = dialog.querySelector(".error");
  b.setAttribute("aria-disabled", "true");
  busy.add(dialog.id);
  showError(box, null);
  try {
    await run();
  } catch (e) {
    showError(dialog.open ? box : $("alert"), e);
  }
  busy.delete(dialog.id);
  b.removeAttribute("aria-disabled");
  poll();
  checkDialogs();
}

/* drawing */

function refocus(key) {
  if (document.activeElement?.dataset.f === key) return;
  [...document.querySelectorAll("[data-f]")].find(e => e.dataset.f === key)?.focus();
}

// put makes box hold nodes, keeping each element that has not changed.
function put(box, nodes) {
  const old = new Map([...box.children].map(n => [n.dataset.key, n]));
  const focused = document.activeElement?.dataset.f;
  let changed = false;
  nodes.forEach((n, i) => {
    const o = old.get(n.dataset.key), use = o?.isEqualNode(n) ? o : n;
    if (box.children[i] !== use) { box.insertBefore(use, box.children[i] || null); changed = true; }
  });
  while (box.children.length > nodes.length) { box.lastChild.remove(); changed = true; }
  if (changed && focused) refocus(focused);
  return changed;
}

// people joins who reaches us, whom we reach and whom we asked, by name.
function people() {
  const all = new Map();
  const get = name => all.get(name) || all.set(name, { name }).get(name);
  for (const c of state.connections) get(c.name).conn = c;
  for (const r of state.reach) get(r.name).reach = r;
  for (const p of state.pending) get(p.name).pending = p;
  return [...all.values()];
}

const offered = () => new Set(state.agents.flatMap(a => a.actions.map(x => a.name + "/" + x.name)));

// compare says how the user finds out whether a request comes from the person they invited
function compare(r) {
  const who = pretty(r.name);
  return r.check ? ["Check code ", h("b", { class: "check", dir: "ltr" }, r.check), `. Call ${who}. Confirm only if their screen shows the same code.`] : [];
}
const myCheck = (p, who) => p.state === "waiting" && p.check && h("p", { class: "small" }, "Check code ", h("b", { class: "check", dir: "ltr" }, p.check), `. Read it to ${who} on the phone.`);

function render() {
  if (!state) return;
  const list = people(), pendingFiles = state.pending_sends || [], asks = state.requests.length + pendingFiles.length;
  document.title = (asks ? `(${asks}) ` : "") + "Actum";

  let changed = put($("problems"), state.problems.map(p => h("div", { class: "problem", "data-key": p.code + p.message }, theirs(p.message, "b"), theirs(p.fix))));

  $("waiting").hidden = !asks;
  changed = put($("waiting-list"), state.requests.map(r => h("li", { "data-key": r.id },
    h("div", { class: "who" }, h("h3", {}, pretty(r.name) + " wants to connect"),
      h("p", { class: "small" }, ...compare(r)),
      h("p", { class: "small" }, "From “", theirs([...r.said_name].slice(0, 30).join(""), "bdi"), "”, with your invite, asked " + ago(r.asked))),
    button("Confirm…", "confirm:" + r.id, () => openConfirm(r.id), { cls: "main", name: "Confirm " + pretty(r.name) }),
    button("Refuse", "refuse:" + r.id, () => act("refuse:" + r.id, () => api("POST", `/api/requests/${encodeURIComponent(r.id)}/refuse`)), { name: "Refuse " + pretty(r.name) })
  ))) || changed;
  changed = put($("pending-sends"), pendingFiles.map(ps => h("li", { "data-key": ps.id },
    h("div", { class: "who" },
      h("h3", {}, `${pretty(ps.from)} wants to send ${ps.files.length} file${ps.files.length === 1 ? "" : "s"} to ${ps.to}`),
      ...ps.files.map(f => h("p", { class: "small" },
        theirs(f.name, "b"), ` (${f.media_type}, ${formatBytes(f.size)}, sha256:${f.sha256.slice(0, 12)})`,
        f.warning && h("span", { class: "bad" }, " — " + f.warning)))),
    ps.can_native && button("Send via Actum", "native:" + ps.id, () => act("native:" + ps.id, () => api("POST", `/api/files/pending/${encodeURIComponent(ps.id)}/choose`, { mode: "native" })), { cls: "main" }),
    button("Send via GitHub…", "github:" + ps.id, () => openGitHubSend(ps.id), { cls: ps.can_native ? "" : "main" }),
    button("Cancel", "cancel-file:" + ps.id, () => act("cancel-file:" + ps.id, () => api("POST", `/api/files/pending/${encodeURIComponent(ps.id)}/choose`, { mode: "cancel" })), { cls: "quiet" })
  ))) || changed;

  $("offer").hidden = state.icon || !!localStorage.getItem(OFFERED);

  const empty = !list.length && !asks;
  $("first").hidden = !empty;
  $("people").hidden = empty;
  changed = put($("people-list"), list.map(personCard)) || changed;

  $("no-agents").hidden = !!state.agents.length;
  changed = put($("agent-list"), state.agents.map(agentCard)) || changed;

  $("quiet").hidden = !!state.events.length;
  $("events").hidden = !state.events.length;
  put($("events"), state.events.map(eventRow));

  checkDialogs();
  if (changed) draw();
}

function personCard({ name, conn, reach, pending }) {
  const who = pretty(name), path = "/api/connections/" + encodeURIComponent(name);
  if (!conn && !reach) {
    const words = {
      waiting: `You asked to reach ${who} ${ago(pending.asked)}. Waiting for their yes.`,
      refused: `${who} said no to your request.`,
      failed: `Your request to reach ${who} did not go through.`,
    }[pending.state];
    return h("article", { class: "card pending", "data-key": name }, h("h3", {}, who), soft(words), myCheck(pending, who), h("div", { class: "acts" }, dropPending(name, pending)));
  }
  const ticks = conn ? conn.allowed.filter(t => offered().has(t)) : [];
  const card = h("article", { class: "card person", "data-key": name, "data-to": ticks.join(" "), "data-off": conn?.paused },
    conn && h("span", { class: conn.paused ? "port" : "port live" }),
    h("div", { class: "row" }, h("h3", {}, who), conn?.paused && h("span", { class: "status paused" }, "Paused")));
  if (conn?.paused) card.append(soft("Cannot reach you until you resume"));
  else if (conn) {
    const fill = h("i");
    fill.style.width = Math.min(100, 100 * conn.used / conn.per_hour) + "%";
    card.append(h("div", { class: "meter" }, fill), soft(`${conn.used} of ${conn.per_hour} calls this hour`),
      h("p", { class: "small uses" }, "Can use: " + (ticks.map(t => pretty(t.split("/")[1])).join(", ") || "nothing yet")));
    if (conn.other) card.append(soft("Not an Actum hub"));
  } else card.append(soft("Cannot reach you"));
  if (conn?.again || reach?.again) card.append(soft("Remove each other, then connect again: Actum changed on one side since you connected."));
  if (reach?.clock_minutes) card.append(soft(`Your clock and ${who}'s differ by ${reach.clock_minutes} minutes. Nothing is sent until that is fixed.`));
  if (reach) card.append(offerLine(name, who));
  if (pending) card.append(soft({
    waiting: `You asked to reach ${who} ${ago(pending.asked)}. Waiting for their yes.`,
    refused: `${who} said no to your request.`,
    failed: `Your request to reach ${who} did not go through.`,
  }[pending.state]), myCheck(pending, who) || "");
  const acts = h("div", { class: "acts" }, button("Change…", "change:" + name, () => openChange(name), { cls: "quiet", name: "Change " + who }));
  if (conn) {
    const word = conn.paused ? "Resume" : "Pause";
    acts.append(button(word, "pause:" + name, () => act("pause:" + name, () => api("PATCH", path, { paused: !conn.paused })),
      { cls: "quiet", iconName: conn.paused ? "play" : "pause", name: word + " " + who }));
  }
  if (pending) acts.append(dropPending(name, pending));
  card.append(acts);
  return card;
}

function dropPending(name, pending) {
  return button(pending.state === "waiting" ? "Stop asking" : "Clear", "pending:" + name,
    () => act("pending:" + name, () => api("DELETE", "/api/pending/" + encodeURIComponent(name))), { cls: "quiet" });
}

function offerLine(name, who) {
  const o = offers.get(name);
  if (o?.failed) return h("p", { class: "small soft" }, who + " does not answer right now.");
  if (!o?.actions) return soft(`Asking what you can use at ${who}…`);
  const agents = [...new Set(o.actions.map(a => pretty(a.agent)))];
  if (!agents.length) return soft(`${who} lets you use nothing yet.`);
  return h("p", { class: "small" }, `You can ask ${who}'s agent${agents.length > 1 ? "s" : ""} `,
    ...agents.flatMap((a, i) => [i ? ", " : "", h("b", {}, a)]));
}

// askOffers asks each hub we reach at most once a minute what we may use there.
function askOffers() {
  const names = new Set(state.reach.map(r => r.name));
  for (const name of offers.keys()) if (!names.has(name)) offers.delete(name);
  for (const name of names) {
    const o = offers.get(name) || offers.set(name, { at: 0 }).get(name);
    if (o.busy || Date.now() - o.at < 60000) continue;
    o.busy = true;
    api("GET", `/api/reach/${encodeURIComponent(name)}/offers`)
      .then(d => { o.actions = d.actions; o.failed = false; }, () => { o.failed = true; })
      .finally(() => { o.busy = false; o.at = Date.now(); render(); });
  }
}

function agentCard(a) {
  const words = { running: "Running", stopped: "Stopped", broken: "Has an error" };
  const card = h("article", { class: a.status === "stopped" ? "card agent idle" : "card agent", "data-key": a.file },
    h("div", { class: "row" }, h("h3", {}, theirs(pretty(a.name))), h("span", { class: "status " + a.status }, words[a.status])),
    ...a.problems.map(p => h("div", { class: "problem" }, theirs((p.where ? p.where + ": " : "") + sentence(p.message), "b"), theirs(sentence(p.fix)))));
  if (a.actions.length) card.append(h("ul", {}, ...a.actions.map(x => {
    const tick = a.name + "/" + x.name;
    const may = state.connections.filter(c => c.allowed.includes(tick));
    const last = state.events.find(e => e.agent === a.name && e.action === x.name);
    const note = !may.length ? a.status !== "stopped" && "Nobody may use it" : last && pretty(last.conn) + ", " + ago(last.at);
    return h("li", { "data-tick": tick, title: x.description },
      h("span", { class: a.status === "running" && may.some(c => !c.paused) ? "port live" : "port" }),
      h("span", {}, pretty(x.name)), note && h("span", { class: "small soft" }, note));
  })));
  const op = (word, verb, iconName) => {
    const key = `${verb === "reload" ? "reload" : "toggle"}:${a.name}`;
    return button(word, key, () => act(key, () => api("POST", `/api/agents/${encodeURIComponent(a.name)}/${verb}`)),
      { cls: "quiet", iconName, name: word + " " + pretty(a.name) });
  };
  card.append(h("div", { class: "acts" },
    a.status === "running" && op("Stop", "stop", "stop"),
    a.status === "stopped" && op("Start", "start", "play"),
    a.status !== "stopped" && op("Reload", "reload", "reload")));
  return card;
}

function eventRow(e) {
  const at = new Date(e.at), who = pretty(e.conn);
  const noted = { asked: `${who} asked to connect`, confirmed: `You confirmed ${who}`, refused: `You refused ${who}`, removed: `You removed ${who}`,
    moved: `${who} has a new address`, bad_key: "A wrong key was used" }[e.kind];
  if (noted) return h("li", { "data-key": [e.at, e.kind, e.conn].join() }, h("time", { class: "soft", datetime: e.at }, when(at)), h("span", {}, noted));
  const end = { COMPLETED: e.took_ns < 1e8 ? "Answered at once" : "Answered in " + (e.took_ns / 1e9).toFixed(1) + " s", FAILED: "Failed", CANCELED: "Stopped" }[e.state] || e.state;
  return h("li", { "data-key": [e.at, e.conn, e.agent, e.action].join() },
    h("time", { class: "soft", datetime: e.at }, when(at)),
    h("span", {}, h("b", {}, pretty(e.conn)), " used " + pretty(e.action)),
    h("span", { class: e.state === "FAILED" ? "small bad" : "small soft" }, end),
    e.text && theirs(e.text, "q"));
}

// draw: a wire has the bend of the logo: straight, 45 degrees, straight
function draw() {
  const board = $("board"), wires = $("wires");
  wires.replaceChildren();
  if (shown !== "hub" || innerWidth <= 760) return;
  const o = board.getBoundingClientRect();
  const mid = p => { const r = p.getBoundingClientRect(); return [r.left + r.width / 2 - o.left, r.top + r.height / 2 - o.top]; };
  const rows = new Map([...board.querySelectorAll("li[data-tick]")].map(li => [li.dataset.tick, li]));
  const all = [...board.querySelectorAll(".person")].flatMap(p => p.dataset.to.split(" ").filter(t => rows.has(t))
    .map(t => [p, rows.get(t), ...mid(p.querySelector(".port")), ...mid(rows.get(t).querySelector(".port"))]));
  let n = 0;
  // the longest way down turns first, so one person's wires do not cross
  for (const [p, row, x1, y1, x2, y2] of all.sort((a, b) => (b[5] - b[3]) - (a[5] - a[3]))) {
    const room = x2 - x1 - 24, d = Math.min(Math.abs(y2 - y1), room), lane = x1 + 12 + (n++ * 14) % Math.max(room - d + 1, 1);
    const w = document.createElementNS("http://www.w3.org/2000/svg", "path");
    const s = Math.sign(y2 - y1), up = Math.abs(y2 - y1) - d;
    w.setAttribute("d", `M${x1} ${y1}H${lane}l${d / 2} ${s * d / 2}v${s * up}l${d / 2} ${s * d / 2}H${x2}`);
    if ("off" in p.dataset || row.closest(".idle")) w.classList.add("off");
    w.dataset.person = p.dataset.key;
    wires.append(w);
  }
  light(focusWire);
}

function light(name) {
  focusWire = name;
  const paths = [...$("wires").children];
  $("wires").classList.toggle("focus", paths.some(w => w.dataset.person === name));
  for (const w of paths) w.classList.toggle("on", w.dataset.person === name);
}

/* dialogs */

// open shows a dialog, and afterwards returns to the button that opened it, even if that was drawn again.
function open(dialog) {
  for (const d of dialogs) if (d.open) d.close(); // which gives the focus back to what opened it
  const from = document.activeElement?.dataset.f || document.activeElement?.id;
  showError(dialog.querySelector(".error"), null);
  const gone = dialog.querySelector(".gone");
  if (gone) gone.hidden = true;
  dialog.querySelector("footer .main")?.removeAttribute("aria-disabled");
  dialog.addEventListener("close", () => {
    if (dialogs.some(d => d.open) || !from) return;
    if ($(from)) $(from).focus(); else refocus(from);
  }, { once: true });
  dialog.showModal();
}

// same is the connection a dialog was opened for: its name may belong to a new person by now.
const same = d => state.connections.find(c => c.name === d.dataset.name && c.since === d.dataset.since);
// fresh asks first, as another window may have changed them since the last look.
const fresh = async d => { state = await api("GET", "/api/state"); return same(d); };

// checkDialogs says in an open dialog when what it is about is gone. What was typed stays.
function checkDialogs() {
  if (!state) return;
  const conn = name => state.connections.some(c => c.name === name);
  const check = (dialog, there, words) => {
    if (!dialog.open || busy.has(dialog.id)) return;
    const gone = dialog.querySelector(".gone"), go = dialog.querySelector("footer .main");
    gone.textContent = words;
    gone.hidden = there;
    if (there) go.removeAttribute("aria-disabled"); else go.setAttribute("aria-disabled", "true");
  };
  const c = $("confirm-dialog"), ch = $("change-dialog"), r = $("remove-dialog"), gs = $("github-send-dialog");
  check(c, state.requests.some(q => q.id === c.dataset.id), "This request is no longer waiting.");
  check(ch, "reachOnly" in ch.dataset ? conn(ch.dataset.name) || state.reach.some(x => x.name === ch.dataset.name) : same(ch), pretty(ch.dataset.name || "") + " is no longer connected.");
  check(r, same(r), pretty(r.dataset.name || "") + " is no longer connected.");
  check(gs, (state.pending_sends || []).some(ps => ps.id === gs.dataset.id), "This pending file send is no longer waiting.");
}

function formatBytes(n) {
  if (n >= 1073741824) return (n / 1073741824).toFixed(1) + " GiB";
  if (n >= 1048576) return (n / 1048576).toFixed(1) + " MiB";
  if (n >= 1024) return (n / 1024).toFixed(1) + " KiB";
  return n + " B";
}

function updateGitHubSendFields() {
  const create = $("github-mode-create").checked;
  $("github-private-row").hidden = !create;
  $("github-collab-row").hidden = !create || !$("github-send-private").checked;
  $("github-repo-label").firstChild.textContent = create ? "New repository name" : "Existing repository (owner/repo)";
}

function openGitHubSend(id) {
  const ps = (state.pending_sends || []).find(x => x.id === id);
  if (!ps) return;
  const d = $("github-send-dialog");
  $("github-send-form").reset();
  d.dataset.id = id;
  $("github-send-about").textContent = `Files are AES-256-GCM encrypted before upload. Only ${ps.to} receives the decryption key.`;
  const existing = (state.storage || []).find(s => s.kind === "github" && s.repo)?.repo || ps.suggested_repo || "";
  $("github-send-repo").value = existing;
  $("github-mode-existing").checked = !!existing;
  $("github-mode-create").checked = !existing;
  if (!existing) $("github-send-repo").value = "actum-drops";
  $("github-token-row").hidden = !!ps.has_gh_cli;
  $("github-remember-row").hidden = !!ps.has_warning;
  updateGitHubSendFields();
  open(d);
}

// picks is a box of ticks for each agent that offers something, plus old ticks that nothing offers now.
function picks(box, ticked = []) {
  const row = (tick, on, label, about) => {
    const input = h("input", { type: "checkbox", value: tick });
    input.checked = on;
    return h("label", { class: "tick" }, input, h("span", {}, h("b", {}, label), theirs(about)));
  };
  const sets = state.agents.filter(a => a.actions.length).map(a => h("fieldset", {}, h("legend", {}, pretty(a.name)),
    ...a.actions.map(x => row(a.name + "/" + x.name, ticked.includes(a.name + "/" + x.name), pretty(x.name), x.description))));
  const now = offered(), old = ticked.filter(t => !now.has(t));
  if (old.length) sets.push(h("fieldset", {}, h("legend", {}, "Has an error"), ...old.map(t => {
    const [agent, action] = t.split("/");
    return row(t, true, pretty(agent) + ": " + pretty(action), "Cannot be used until the error is fixed. It stays ticked until you untick it.");
  })));
  box.replaceChildren(...sets.length ? sets : [soft("Your agents offer nothing to use right now.")]);
}

// chosen is the ticks of box that may still be sent.
const chosen = (box, keep = []) => {
  const may = offered();
  return [...box.querySelectorAll("input:checked")].map(i => i.value).filter(t => may.has(t) || keep.includes(t));
};

function openInvite() {
  $("invite-form").reset();
  inviteStep(false);
  open($("invite-dialog"));
}

function inviteStep(choosing) {
  $("invite-picks").hidden = !choosing;
  $("invite-go").textContent = !$("invite-other").checked ? "Make the link" : choosing ? "Make the key" : "Choose what they may use";
}

function copyButton(label, text) {
  const b = h("button", { type: "button" }, icon("copy"), label);
  b.onclick = async () => {
    try {
      await navigator.clipboard.writeText(text);
      b.replaceChildren(icon("copy"), "Copied");
    } catch {
      showError($("made-dialog").querySelector(".error"), { message: "Could not copy.", fix: "Select the text and copy it yourself." });
    }
  };
  return b;
}

// made shows a link or a key once: it is gone when the dialog closes.
function made(name, got) {
  const who = pretty(name), part = (text, label) => h("div", { class: "address" }, h("p", { class: "code", dir: "ltr" }, text), copyButton(label, text));
  $("made-title").textContent = got.link ? "Send this link to " + who : "Give this to " + who;
  if (got.link) {
    $("made-body").replaceChildren(part(got.link, "Copy link"),
      h("p", { class: "soft" }, `It works once, until tomorrow at ${clock(new Date())}. It is shown only now. When ${who} uses it, you are asked here.`));
  } else {
    const where = got.addresses?.map(a => h("div", {}, h("p", {}, pretty(a.agent) + ": " + pretty(a.action)), part(a.url, "Copy address")));
    $("made-body").replaceChildren(h("p", { class: "soft" }, "This is shown only now. Paste the key into their program."), part(got.key, "Copy key"),
      ...where || [h("p", { class: "soft" }, "They may use nothing yet, so there is no address. Tick actions with Change.")]);
  }
  open($("made-dialog"));
}

function openConfirm(id) {
  const r = state.requests.find(q => q.id === id);
  if (!r) return;
  const d = $("confirm-dialog"), who = pretty(r.name);
  $("confirm-form").reset();
  d.dataset.id = id;
  d.dataset.name = r.name;
  $("confirm-title").textContent = `What may ${who} use?`;
  $("confirm-check").replaceChildren(...compare(r));
  $("confirm-about").textContent = `${who} cannot use anything that is not ticked. You can change this later.`;
  picks($("confirm-picks"));
  $("confirm-limit").value = 60;
  $("confirm-back-row").hidden = !r.back_invite;
  $("confirm-back-title").textContent = `Also ask to reach ${who}'s agents`;
  $("confirm-back-about").textContent = `${who} confirms it on their side`;
  $("confirm-go").textContent = "Confirm " + who;
  open(d);
}

function openChange(name) {
  const c = state.connections.find(x => x.name === name), d = $("change-dialog"), who = pretty(name);
  d.dataset.name = name;
  d.dataset.since = c?.since || "";
  if (c) delete d.dataset.reachOnly; else d.dataset.reachOnly = "";
  $("change-title").textContent = c ? `What may ${who} use?` : who;
  if (c) picks($("change-picks"), c.allowed); else $("change-picks").replaceChildren(soft(`${who} cannot reach you. You can reach them.`));
  $("change-limit").value = c ? c.per_hour : 60;
  $("change-limit-row").hidden = !c;
  $("change-go").hidden = !c;
  $("change-remove").hidden = !c;
  $("change-remove").textContent = `Remove ${who}…`;
  $("change-stop").hidden = !state.reach.some(x => x.name === name);
  open(d);
}

function openRemove() {
  const name = $("change-dialog").dataset.name, d = $("remove-dialog"), who = pretty(name);
  d.dataset.name = name;
  d.dataset.since = $("change-dialog").dataset.since;
  $("remove-title").textContent = `Remove ${who}?`;
  $("remove-about").textContent = `${who} can no longer reach your agents, and what is running for ${who} stops. To connect again, you send a new invite.`;
  $("remove-keep").textContent = "Keep " + who;
  $("remove-go").textContent = "Remove " + who;
  open(d);
}

async function listLogins() {
  const { logins } = await api("GET", "/api/logins");
  const mine = localStorage.getItem(LOGIN_ID);
  put($("logins-list"), logins.map(l => h("li", { "data-key": l.id },
    h("span", {}, theirs(l.device || "A window", "b"), h("br"), h("span", { class: "small soft" }, l.id === mine ? "This window" : "Used " + ago(l.used))),
    l.id !== mine && button("Sign out", "signout:" + l.id, b => submit($("logins-dialog"), b, async () => {
      await api("DELETE", "/api/logins/" + encodeURIComponent(l.id));
      await listLogins();
    }), { name: "Sign out " + (l.device || "the window") }))));
}

function form(name, run) {
  $(name + "-form").onsubmit = e => {
    e.preventDefault();
    submit($(name + "-dialog"), $(name + "-go"), run);
  };
}

// answerOffer ends the offer of an icon for good in this browser, whatever the answer.
function answerOffer(add) {
  localStorage.setItem(OFFERED, "1");
  const body = { desktop: $("offer-desktop").checked, at_login: $("offer-login").checked };
  if (add) act("offer", () => api("POST", "/api/desk", body)); else render();
}

/* signing in */

function signOut() {
  localStorage.removeItem(LOGIN);
  localStorage.removeItem(LOGIN_ID);
  state = null;
  offers.clear();
  for (const d of dialogs) if (d.open) d.close();
  view("signedout");
}

function device() {
  const ua = navigator.userAgent;
  const name = [["Edg/", "Edge"], ["OPR/", "Opera"], ["Firefox/", "Firefox"], ["Chrome/", "Chrome"], ["Safari/", "Safari"]].find(([mark]) => ua.includes(mark))?.[1] || "Browser";
  return matchMedia("(display-mode: standalone)").matches ? name + " app" : name;
}

async function signIn(code) {
  const box = $("signin-error");
  showError(box, null);
  try {
    const { login } = await api("POST", "/api/login/trade", { code, device: device() });
    localStorage.setItem(LOGIN, login);
    localStorage.removeItem(LOGIN_ID);
    $("signin-link").value = "";
  } catch (e) {
    showError(box, e);
    return;
  }
  try { // the trade does not say which login this is: the list is oldest first, so it is the newest of our kind
    const { logins } = await api("GET", "/api/logins");
    localStorage.setItem(LOGIN_ID, logins.filter(l => l.device === device()).at(-1).id);
  } catch { /* only the mark "This window" is missing */ }
}

// takeCode signs in with a code of the address, which is cleaned at once, also when the code cannot be used.
async function takeCode() {
  const code = new URLSearchParams(location.hash.slice(1)).get("login");
  if (location.hash) history.replaceState(null, "", location.pathname);
  if (code) await signIn(code);
}

/* wiring */

$("signin-form").onsubmit = async e => {
  e.preventDefault();
  if ($("signin-go").getAttribute("aria-disabled") === "true") return;
  $("signin-go").setAttribute("aria-disabled", "true");
  const text = $("signin-link").value.trim();
  await signIn(text.split("#login=").pop());
  $("signin-go").removeAttribute("aria-disabled");
  poll();
};
for (const id of ["invite-open", "invite-first"]) $(id).onclick = openInvite;
for (const id of ["connect-open", "connect-first"]) $(id).onclick = () => { $("connect-form").reset(); open($("connect-dialog")); };
$("logins-open").onclick = () => {
  const d = $("logins-dialog");
  $("logins-list").replaceChildren();
  open(d);
  listLogins().catch(e => showError(d.querySelector(".error"), e));
};
if (!navigator.userAgent.includes("Windows")) $("offer-title").textContent = "Put Actum in your applications?";
$("offer-add").onclick = () => answerOffer(true);
$("offer-no").onclick = () => answerOffer(false);
$("alert-close").onclick = () => showError($("alert"), null);
for (const b of document.querySelectorAll("[data-close]")) b.onclick = () => b.closest("dialog").close();
$("made-dialog").addEventListener("close", () => $("made-body").replaceChildren());
$("invite-other").onchange = () => inviteStep(false);

$("invite-form").onsubmit = e => {
  e.preventDefault();
  const other = $("invite-other").checked, name = $("invite-name").value.trim();
  if (other && $("invite-picks").hidden) { // the addresses depend on the actions, so they are asked first
    if (!state) return;
    picks($("invite-picks"));
    inviteStep(true);
    return;
  }
  const d = $("invite-dialog");
  submit(d, $("invite-go"), async () => {
    const got = await api("POST", "/api/invites", { name, other, actions: other ? chosen($("invite-picks")) : [] });
    d.close();
    made(name, got);
  });
};
form("connect", async () => {
  await api("POST", "/api/connect", { link: $("connect-link").value.trim(), name: $("connect-name").value.trim(), back: $("connect-back").checked });
  $("connect-dialog").close();
});
form("confirm", async () => {
  const d = $("confirm-dialog");
  await api("POST", `/api/requests/${encodeURIComponent(d.dataset.id)}/confirm`, {
    allowed: chosen($("confirm-picks")), per_hour: Number($("confirm-limit").value),
    back: !$("confirm-back-row").hidden && $("confirm-back").checked,
  });
  d.close();
});
form("change", async () => {
  const d = $("change-dialog"), c = await fresh(d);
  if (!c) return;
  await api("PATCH", "/api/connections/" + encodeURIComponent(c.name), { allowed: chosen($("change-picks"), c.allowed), per_hour: Number($("change-limit").value) });
  d.close();
});
$("change-remove").onclick = openRemove;
$("change-stop").onclick = () => submit($("change-dialog"), $("change-stop"), async () => {
  const d = $("change-dialog");
  if (!("reachOnly" in d.dataset) && !await fresh(d)) return;
  await api("DELETE", "/api/reach/" + encodeURIComponent(d.dataset.name));
  $("change-stop").hidden = true;
  if ("reachOnly" in $("change-dialog").dataset) $("change-dialog").close();
});
form("remove", async () => {
  const d = $("remove-dialog");
  if (!await fresh(d)) return;
  await api("DELETE", "/api/connections/" + encodeURIComponent(d.dataset.name));
  d.close();
});
for (const id of ["github-mode-existing", "github-mode-create", "github-send-private"]) $(id).onchange = updateGitHubSendFields;
form("github-send", async () => {
  const d = $("github-send-dialog");
  const create = $("github-mode-create").checked;
  await api("POST", `/api/files/pending/${encodeURIComponent(d.dataset.id)}/choose`, {
    mode: "github",
    create_repo: create,
    repo: $("github-send-repo").value.trim(),
    private: create ? $("github-send-private").checked : false,
    collaborator: create ? $("github-send-collab").value.trim() : "",
    token: $("github-send-token").value.trim(),
    remember: !$("github-remember-row").hidden && $("github-send-remember").checked,
  });
  d.close();
});

for (const type of ["pointerover", "focusin"]) $("people").addEventListener(type, e => light(e.target.closest(".person")?.dataset.key || ""));
for (const type of ["pointerleave", "focusout"]) $("people").addEventListener(type, () => light(""));
new ResizeObserver(draw).observe($("board"));
document.addEventListener("visibilitychange", () => document.hidden ? clearTimeout(timer) : poll());
addEventListener("storage", poll); // another window signed in or out
addEventListener("hashchange", () => takeCode().then(poll));

navigator.serviceWorker?.register("sw.js").catch(() => {}); // without it only the page for a stopped hub is missing
takeCode().then(poll);
