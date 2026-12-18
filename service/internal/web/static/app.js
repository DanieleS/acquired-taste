// Acquired Taste — the web app. One game at a time: say how it went, how much you liked it (or,
// for a game never played, whether it interests you), next.
"use strict";

const COVER = (id, size = "t_cover_big_2x") => `https://images.igdb.com/igdb/image/upload/${size}/${id}.jpg`;
const PLAYED = new Set(["tried", "playing", "finished", "abandoned"]);
const STATUS_WORD = { not_played: "Non giocato", tried: "Provato", playing: "In corso", finished: "Finito", abandoned: "Abbandonato" };
const SCORE_WORD = { 20: "Brutto", 40: "Così così", 60: "Buono", 80: "Bello", 100: "Capolavoro" };
const INTEREST_WORD = { yes: "Mi interessa", maybe: "Boh", no: "Non fa per me" };
const FAMILIES = [
  ["PlayStation", [[7, "PlayStation"], [8, "PlayStation 2"], [9, "PlayStation 3"], [48, "PlayStation 4"], [167, "PlayStation 5"], [38, "PSP"], [46, "PS Vita"]]],
  ["Nintendo", [[130, "Switch"], [508, "Switch 2"], [41, "Wii U"], [5, "Wii"], [21, "GameCube"], [4, "Nintendo 64"], [19, "SNES"], [18, "NES"], [37, "Nintendo 3DS"], [20, "Nintendo DS"], [24, "Game Boy Advance"], [22, "Game Boy Color"], [33, "Game Boy"]]],
  ["Xbox", [[169, "Xbox Series"], [49, "Xbox One"], [12, "Xbox 360"], [11, "Xbox"]]],
  ["Altro", [[6, "PC, fuori da Playnite"]]],
];

const $ = (sel, root = document) => root.querySelector(sel);
const el = (tag, props = {}, ...kids) => {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...kids.filter((k) => k != null));
  return n;
};

// --- API ------------------------------------------------------------------------------------

async function api(path, opts = {}) {
  const res = await fetch(path, { headers: { "Content-Type": "application/json" }, ...opts });
  if (res.status === 401 || res.status === 403 || res.redirected) {
    location.reload(); // the login in front of the app has expired
    throw new Error("sessione scaduta");
  }
  if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
  return res.status === 204 ? null : res.json();
}

const saveRating = (id, r) => api(`/api/ratings/${id}`, { method: "PUT", body: JSON.stringify(r) });
const deleteRating = (id) => api(`/api/ratings/${id}`, { method: "DELETE" });

// --- State ----------------------------------------------------------------------------------

const state = {
  view: "libreria",
  queue: [],          // cards waiting
  current: null,      // card on screen
  pick: {},           // what's been chosen on it
  history: [],        // judged cards, for undo
  seen: new Set(),    // judged or skipped this session: never shown twice
  source: null,       // { kind: "library" } | { kind: "discover", platform, name, offset, done } | { kind: "one", back }
  stats: null,
  loading: false,
};

// --- Views ----------------------------------------------------------------------------------

function show(view) {
  state.view = view;
  for (const a of document.querySelectorAll(".tabs a")) {
    a.toggleAttribute("aria-current", a.dataset.view === view);
    if (a.dataset.view === view) a.setAttribute("aria-current", "page");
  }
  for (const id of ["pane-storico", "pane-cerca", "pane-votati", "stage", "empty"]) $("#" + id).hidden = true;
  setBackdrop(null);
  if (view === "libreria") startLibrary();
  else if (view === "storico") showPlatforms();
  else if (view === "cerca") { $("#pane-cerca").hidden = false; $("#search-input").focus(); }
  else if (view === "votati") showRated();
  renderProgress();
}

function route() {
  const view = location.hash.slice(1) || "libreria";
  show(["libreria", "storico", "cerca", "votati"].includes(view) ? view : "libreria");
}

function emptyPane(title, text, link) {
  const pane = $("#empty");
  pane.replaceChildren(el("h1", { className: "pane-title", textContent: title }), el("p", { textContent: text }));
  if (link) pane.lastChild.append(" ", el("a", { href: link[0], textContent: link[1] }));
  pane.hidden = false;
  $("#stage").hidden = true;
  setBackdrop(null);
}

// --- Progress -------------------------------------------------------------------------------

async function loadStats() {
  try { state.stats = await api("/api/stats"); } catch { state.stats = null; }
  renderProgress();
}

function renderProgress() {
  const p = $("#progress");
  const s = state.stats;
  if (!s) { p.textContent = ""; return; }
  const n = (x) => x.toLocaleString("it-IT");
  if (state.view === "libreria") p.textContent = `${n(s.library_labeled)} di ${n(s.library)} giochi della libreria`;
  else if (state.view === "storico" || state.view === "cerca") p.textContent = !s.elsewhere ? "" : s.elsewhere === 1 ? "1 gioco fuori dalla libreria" : `${n(s.elsewhere)} giochi fuori dalla libreria`;
  else p.textContent = s.pending ? `${n(s.pending)} da scrivere in Playnite` : "";
}

// --- Sources of cards -----------------------------------------------------------------------

function startLibrary() {
  state.source = { kind: "library" };
  state.queue = [];
  next();
}

function showPlatforms() {
  const box = $("#platforms");
  if (!box.childElementCount) {
    for (const [family, list] of FAMILIES) {
      const row = el("div");
      for (const [id, name] of list) {
        row.append(el("button", { type: "button", textContent: name, onclick: () => startDiscover(id, name) }));
      }
      box.append(el("div", { className: "family" }, el("h2", { textContent: family }), row));
    }
  }
  $("#pane-storico").hidden = false;
}

function startDiscover(platform, name) {
  state.source = { kind: "discover", platform, name, offset: 0, done: false };
  state.queue = [];
  $("#pane-storico").hidden = true;
  next();
}

async function refill() {
  const src = state.source;
  if (state.loading || !src || src.kind === "one") return;
  state.loading = true;
  try {
    if (src.kind === "library") {
      const exclude = [...state.seen, ...state.queue.map((c) => c.igdb_id)].slice(-400).join(",");
      const cards = await api(`/api/queue?limit=20&exclude=${exclude}`);
      state.queue.push(...cards.filter((c) => !state.seen.has(c.igdb_id)));
    } else if (src.kind === "discover") {
      // A page may be all games already judged: keep going a few pages before giving up.
      for (let tries = 0; tries < 4 && !src.done && state.queue.length < 8; tries++) {
        const page = await api(`/api/discover?platform=${src.platform}&offset=${src.offset}`);
        src.offset = page.next_offset;
        if (!page.cards.length && src.offset > 400) src.done = true;
        state.queue.push(...page.cards.filter((c) => !state.seen.has(c.igdb_id) && !state.queue.some((q) => q.igdb_id === c.igdb_id)));
      }
    }
  } finally {
    state.loading = false;
  }
}

async function next() {
  if (state.queue.length < 5) {
    try { await refill(); } catch (e) { return emptyPane("Non riesco a caricare i giochi", e.message); }
  }
  const card = state.queue.shift();
  if (!card) {
    if (state.source?.kind === "library") {
      return emptyPane("Libreria fatta", "Hai giudicato tutti i giochi della libreria. Quelli giocati altrove li trovi nello", ["#storico", "Storico."]);
    }
    if (state.source?.kind === "discover") {
      return emptyPane(`Finiti i giochi per ${state.source.name}`, "Non ci sono altri giochi noti da mostrare. Se ne manca uno, puoi", ["#cerca", "cercarlo."]);
    }
    return route();
  }
  render(card);
  if (state.queue.length < 5) refill().catch(() => {});
}

// --- The card -------------------------------------------------------------------------------

// IGDB's genres, in the words one would use in Italian.
const GENRE = {
  "Point-and-click": "punta e clicca", "Fighting": "picchiaduro", "Shooter": "sparatutto", "Music": "musicale",
  "Platform": "piattaforme", "Puzzle": "rompicapo", "Racing": "corse", "Real Time Strategy (RTS)": "strategia in tempo reale",
  "Role-playing (RPG)": "gioco di ruolo", "Simulator": "simulazione", "Sport": "sport", "Strategy": "strategia",
  "Turn-based strategy (TBS)": "strategia a turni", "Tactical": "tattico", "Hack and slash/Beat 'em up": "hack and slash",
  "Quiz/Trivia": "quiz", "Pinball": "flipper", "Adventure": "avventura", "Indie": "indie", "Arcade": "arcade",
  "Visual Novel": "visual novel", "Card & Board Game": "carte e da tavolo", "MOBA": "MOBA",
};

function genresOf(c) {
  const g = (c.genres || []).map((x) => GENRE[x] || x.toLowerCase());
  return g.length ? g[0][0].toUpperCase() + g.join(", ").slice(1) : "";
}

// One or two plain sentences about the game, from what's known.
function factsOf(c) {
  const date = (d) => new Date(d).toLocaleDateString("it-IT", { day: "numeric", month: "long", year: "numeric" });
  const out = [];
  if (state.source?.kind === "discover") {
    out.push(`${c.played_on}${c.year ? `, ${c.year}` : ""}.`);
  } else if (c.year) {
    out.push(`Uscito nel ${c.year}${c.critics ? `, ${c.critics}/100 per la critica` : ""}.`);
  }
  if (c.sources?.length) {
    const where = "su " + listIt(c.sources);
    if (c.hours) {
      const time = c.hours >= 1.5 ? `${Math.round(c.hours)} ore` : c.hours >= .75 ? "circa un'ora" : "meno di un'ora";
      out.push(`Giocato ${time} ${where}${c.last_played ? `, l'ultima volta il ${date(c.last_played)}` : ""}.`);
    } else {
      out.push(`Ce l'hai ${where}, mai avviato.`);
    }
  } else if (c.in_library) {
    out.push("Ce l'hai in libreria.");
  } else if (c.platforms?.length && state.source?.kind !== "discover") {
    out.push(`Su ${listIt(c.platforms.slice(0, 5))}.`);
  }
  return out.join(" ");
}

function listIt(xs) {
  return xs.length < 2 ? xs.join("") : xs.slice(0, -1).join(", ") + " e " + xs.at(-1);
}

function render(card, { arriving = true } = {}) {
  state.current = card;
  state.committed = null;
  state.pick = { status: card.status ?? null, score: card.score ?? null, interest: card.interest ?? null };
  if (state.pick.status === "not_played" && state.pick.score == null && state.pick.interest == null) state.pick.status = null;

  const node = $("#card-tpl").content.firstElementChild.cloneNode(true);
  const img = $("img", node);
  const fallback = $(".cover-fallback", node);
  if (card.cover) {
    img.src = COVER(card.cover);
    img.onerror = () => { img.remove(); fallback.hidden = false; };
  } else {
    img.remove();
    fallback.hidden = false;
  }
  fallback.textContent = card.name;
  $(".title", node).textContent = card.name;
  $(".facts", node).textContent = factsOf(card);
  $(".genres", node).textContent = genresOf(card);

  node.addEventListener("click", onCardClick);
  if (arriving) node.classList.add("arriving");
  $("#stage").replaceChildren(node);
  $("#stage").hidden = false;
  $("#empty").hidden = true;
  setBackdrop(card.cover);
  paint();
}

function paint() {
  const node = $("#stage .card");
  if (!node) return;
  const { status, score, interest } = state.pick;
  for (const b of node.querySelectorAll("[data-status]")) b.setAttribute("aria-checked", String(b.dataset.status === status));
  // A library game never launched most likely wasn't played: ask whether it interests you, unless
  // a status says it was played (elsewhere, say).
  const neverLaunched = state.current?.in_library && !state.current?.hours && state.source?.kind === "library";
  const notPlayed = status === "not_played" || (status == null && neverLaunched);
  $(".score", node).hidden = notPlayed;
  $(".interest", node).hidden = !notPlayed;
  for (const b of node.querySelectorAll("[data-score]")) {
    const v = Number(b.dataset.score);
    b.setAttribute("aria-checked", String(v === score));
    b.classList.toggle("filled", score != null && v < score);
  }
  for (const b of node.querySelectorAll("[data-interest]")) b.setAttribute("aria-checked", String(b.dataset.interest === interest));
  $('[data-act="next"]', node).disabled = !(status || score != null || interest);
  $('[data-act="undo"]', node).disabled = !state.history.length;
  $('[data-act="skip"] span', node).textContent = state.source?.kind === "one" ? "Indietro" : "Salta";
}

function onCardClick(e) {
  const b = e.target.closest("button");
  if (!b) return;
  if (b.dataset.status) choose("status", b.dataset.status);
  else if (b.dataset.score) choose("score", Number(b.dataset.score));
  else if (b.dataset.interest) choose("interest", b.dataset.interest);
  else if (b.dataset.act === "next") commit();
  else if (b.dataset.act === "skip") skip();
  else if (b.dataset.act === "undo") undo();
}

let autoCommit = null;

function choose(field, value) {
  const p = state.pick;
  p[field] = p[field] === value ? null : value;
  if (field === "status") {
    if (p.status === "not_played") p.score = null;
    else p.interest = null;
  }
  if (field === "score" && p.score != null && !PLAYED.has(p.status)) p.status = p.status === "not_played" || !p.status ? "tried" : p.status;
  if (field === "interest" && p.interest) p.status = "not_played";
  paint();
  // Complete as soon as it says everything: a played game with a score, an unplayed one with an
  // opinion. A short pause lets the choice show before the card leaves.
  clearTimeout(autoCommit);
  const complete = (PLAYED.has(p.status) && p.score != null) || (p.status === "not_played" && p.interest);
  if (complete && field !== "status") autoCommit = setTimeout(commit, 260);
}

let saving = Promise.resolve();

function commit() {
  clearTimeout(autoCommit);
  // Undo waits for this: pressed while the save is on its way, it must undo it, not nothing.
  saving = saving.then(doCommit, doCommit);
  return saving;
}

async function doCommit() {
  const card = state.current;
  const p = { ...state.pick };
  if (!card || state.committed === card || !(p.status || p.score != null || p.interest)) return;
  state.committed = card;
  const rating = { status: p.status, score: p.score, interest: p.interest };
  if (card.played_on && state.source?.kind === "discover") rating.played_on = card.played_on;
  try {
    await saveRating(card.igdb_id, rating);
  } catch (e) {
    state.committed = null;
    flash(`Non salvato: ${e.message}`);
    return;
  }
  state.history.push({ card, before: { status: card.status, score: card.score, interest: card.interest } });
  state.seen.add(card.igdb_id);
  bump(card);
  Object.assign(card, p);
  leave(() => (state.source?.kind === "one" ? state.source.back() : next()));
}

// "Not played" alone is Playnite's default and says nothing.
function saysSomething(r) {
  return (r.status && r.status !== "not_played") || r.score != null || !!r.interest;
}

function bump(card) {
  const s = state.stats;
  if (!s) return;
  if (!saysSomething(card)) {
    if (card.in_library) s.library_labeled++;
    else s.elsewhere++;
  }
  renderProgress();
}

function skip() {
  clearTimeout(autoCommit);
  if (state.source?.kind === "one") return state.source.back();
  if (state.current) state.seen.add(state.current.igdb_id);
  leave(next);
}

async function undo() {
  clearTimeout(autoCommit);
  await saving;
  const last = state.history.pop();
  if (!last) return;
  const { card, before } = last;
  try {
    if (saysSomething(before)) await saveRating(card.igdb_id, before);
    else await deleteRating(card.igdb_id);
  } catch (e) {
    state.history.push(last);
    flash(`Non annullato: ${e.message}`);
    return;
  }
  state.seen.delete(card.igdb_id);
  if (state.current && state.source?.kind !== "one") state.queue.unshift(state.current);
  Object.assign(card, before);
  loadStats();
  render(card);
}

function leave(then) {
  const node = $("#stage .card");
  if (!node || matchMedia("(prefers-reduced-motion: reduce)").matches) return then();
  node.classList.add("leaving");
  node.addEventListener("animationend", then, { once: true });
}

function flash(text) {
  const facts = $("#stage .facts");
  if (facts) facts.textContent = text;
}

// --- Backdrop -------------------------------------------------------------------------------

function setBackdrop(cover) {
  const b = $("#backdrop");
  if (!cover) { b.classList.remove("on"); return; }
  const url = COVER(cover, "t_cover_small");
  const img = new Image();
  img.onload = () => {
    b.style.backgroundImage = `url("${url}")`;
    b.classList.add("on");
  };
  img.src = url;
}

// --- Search and the list of rated games -----------------------------------------------------

let searchTimer = null;
let searchSeq = 0;

async function runSearch() {
  const q = $("#search-input").value.trim();
  const list = $("#search-results");
  const seq = ++searchSeq;
  if (q.length < 2) { list.replaceChildren(); return; }
  let cards;
  try { cards = await api(`/api/search?q=${encodeURIComponent(q)}`); } catch (e) {
    list.replaceChildren(el("li", { className: "verdict", textContent: `Ricerca non riuscita: ${e.message}` }));
    return;
  }
  if (seq !== searchSeq) return;
  if (!cards.length) {
    list.replaceChildren(el("li", {}, el("small", { textContent: `Nessun gioco trovato per “${q}”. Prova con meno parole o col titolo originale.` })));
    return;
  }
  list.replaceChildren(...cards.map((c) => resultRow(c, () => openOne(c, "cerca"))));
}

function verdictOf(c) {
  if (c.score != null) return SCORE_WORD[nearest(c.score)];
  if (c.interest) return INTEREST_WORD[c.interest];
  if (c.status && c.status !== "not_played") return STATUS_WORD[c.status];
  return c.in_library ? "in libreria" : "";
}

function nearest(score) {
  return Math.min(100, Math.max(20, Math.round(score / 20) * 20));
}

function resultRow(c, onclick) {
  const thumb = c.cover ? el("img", { src: COVER(c.cover, "t_thumb"), alt: "", loading: "lazy" }) : el("span", { className: "thumb" });
  const sub = [c.year, c.played_on || c.platforms?.slice(0, 3).join(", ")].filter(Boolean).join(", ");
  return el("li", {}, el("button", { type: "button", onclick },
    thumb,
    el("span", {}, el("strong", { textContent: c.name }), el("small", { textContent: sub })),
    el("span", { className: "verdict", textContent: verdictOf(c) })));
}

function openOne(card, backTo) {
  for (const id of ["pane-storico", "pane-cerca", "pane-votati"]) $("#" + id).hidden = true;
  state.source = {
    kind: "one",
    back: () => {
      $("#stage").hidden = true;
      setBackdrop(null);
      if (backTo === "cerca") { $("#pane-cerca").hidden = false; runSearch(); }
      else showRated();
    },
  };
  if (card.score != null) card.score = nearest(card.score);
  render(card);
}

async function showRated() {
  const list = $("#rated-list");
  $("#pane-votati").hidden = false;
  let cards;
  try { cards = await api("/api/ratings?limit=100"); } catch (e) {
    list.replaceChildren(el("li", {}, el("small", { textContent: `Non riesco a caricare i voti: ${e.message}` })));
    return;
  }
  if (!cards.length) {
    list.replaceChildren(el("li", {}, el("small", { textContent: "Ancora niente. I giochi che giudichi da qui compaiono in questa lista, dal più recente." })));
    return;
  }
  list.replaceChildren(...cards.map((c) => resultRow(c, () => openOne(c, "votati"))));
}

// --- Keyboard -------------------------------------------------------------------------------

const KEYS = {
  n: ["status", "not_played"], p: ["status", "tried"], c: ["status", "playing"], f: ["status", "finished"], a: ["status", "abandoned"],
  1: ["score", 20], 2: ["score", 40], 3: ["score", 60], 4: ["score", 80], 5: ["score", 100],
  s: ["interest", "yes"], b: ["interest", "maybe"], x: ["interest", "no"],
};

document.addEventListener("keydown", (e) => {
  if (e.metaKey || e.ctrlKey || e.altKey || e.target.matches("input, textarea")) return;
  if ($("#stage").hidden || !state.current) return;
  const key = e.key.toLowerCase();
  if (KEYS[key]) { e.preventDefault(); choose(...KEYS[key]); }
  else if (key === "enter") { e.preventDefault(); commit(); }
  else if (key === " ") { e.preventDefault(); skip(); }
  else if (key === "z" || key === "backspace") { e.preventDefault(); undo(); }
  else if (key === "escape" && state.source?.kind === "one") state.source.back();
});

// --- Start ----------------------------------------------------------------------------------

$("#search-form").addEventListener("submit", (e) => { e.preventDefault(); runSearch(); });
$("#search-input").addEventListener("input", () => { clearTimeout(searchTimer); searchTimer = setTimeout(runSearch, 350); });
addEventListener("hashchange", route);
if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
loadStats();
route();
