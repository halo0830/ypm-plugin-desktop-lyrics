// Desktop lyrics plugin for YesPlayMusic 3.2+.
//
// The plugin itself has no window API, so it forwards the playback state and
// lyrics the host gives it to a small companion program it starts with
// host.spawn(). The companion draws the overlay. All messages are one JSON
// object per line on the child's stdin (protocol v1).

const PROTOCOL_VERSION = 1;
const CONFIG_TICK_MS = 700;
const RESYNC_EVERY_TICKS = 7; // about 5 seconds, only while playing
const RETRY_DELAYS = [1000, 2000, 5000, 30000];

// Font sizes the plugin offers, in DIP. The helper clamps to the same range.
const FONT_SIZES = [18, 20, 22, 24, 26, 28, 30, 32, 34, 36];
const DEFAULT_FONT_SIZE = 28;
const LEGACY_SIZES = { small: 20, medium: 28, large: 36 };
const COLOR_PRESETS = {
  white: "#FFFFFF",
  yellow: "#FFD666",
  orange: "#FF9E64",
  red: "#FF6B6B",
  pink: "#FF8FAB",
  purple: "#C9A7FF",
  blue: "#8FD3FF",
  green: "#8FE3C0",
};
const DEFAULT_SPECTRUM_COLOR = "#8FD3FF";
const MAX_WORDS_PER_LINE = 256;
const MAX_WORDS_PER_MESSAGE = 20000;
// Match the helper's per-field limits (500 runes per line/translation, 200
// per word) but count Unicode code points so surrogate pairs are never split.
const MAX_LINE_TEXT = 500;
const MAX_WORD_TEXT = 200;
// Keep serialized lyrics comfortably below the helper's 16 MB line limit.
const MAX_LYRICS_BYTES = 8 * 1024 * 1024;

let proc = null;
let starting = false;
let attempt = 0;
let retryTimer = null;
let writeChain = Promise.resolve();

let lastState = null;
let lastLyrics = null;
let lastConfig = null;
let lastConfigJson = "";
let lastPlaying = false;
let resyncing = false;
let ticks = 0;
let toastShown = false;
let stopped = false;

const encoder = new TextEncoder();

function truncateCodePoints(s, limit) {
  if (s.length <= limit) return s;
  let out = "";
  let n = 0;
  for (const ch of s) {
    if (n++ >= limit) break;
    out += ch;
  }
  return out;
}

// truncateUtf8 returns the longest prefix of s that fits in maxBytes without
// splitting a multi-byte UTF-8 sequence.
function truncateUtf8(s, maxBytes) {
  if (maxBytes <= 0) return "";
  const bytes = encoder.encode(s);
  if (bytes.length <= maxBytes) return s;
  let end = maxBytes;
  while (end > 0 && (bytes[end] & 0xc0) === 0x80) end--;
  return new TextDecoder().decode(bytes.subarray(0, end));
}

function jsonBytes(value) {
  return encoder.encode(JSON.stringify(value)).length;
}

// fitLyricsMessage guarantees the line written to the helper stays under the
// byte budget. Normal lyrics are returned untouched; only pathological
// payloads lose word timings/trailing lines, and raw LRC is shortened.
function fitLyricsMessage(msg, limit = MAX_LYRICS_BYTES) {
  if (jsonBytes(msg) <= limit) return msg;
  if (Array.isArray(msg.lines)) {
    for (const line of msg.lines) delete line.words;
    if (jsonBytes(msg) <= limit) return msg;
    let lo = 0;
    let hi = msg.lines.length;
    while (lo < hi) {
      const mid = Math.ceil((lo + hi) / 2);
      const candidate = { ...msg, lines: msg.lines.slice(0, mid) };
      if (jsonBytes(candidate) <= limit) lo = mid;
      else hi = mid - 1;
    }
    msg.lines = msg.lines.slice(0, lo);
    if (jsonBytes(msg) <= limit) return msg;
  }
  if (msg.lrc) {
    delete msg.translation;
    const base = jsonBytes({ ...msg, lrc: "" });
    msg.lrc = truncateUtf8(msg.lrc, Math.max(0, limit - base - 32));
    if (jsonBytes(msg) <= limit) return msg;
    delete msg.lrc;
  }
  if (msg.translation) delete msg.translation;
  return msg;
}

function platformSupported() {
  return host.platform === "windows" && (host.arch === "amd64" || host.arch === "x64");
}

function exePath() {
  return "bin/windows-x64/ypm-desktop-lyrics.exe";
}

function fontSizeSetting() {
  const raw = String(host.setting("fontSize") || "").trim();
  if (raw) {
    const n = parseInt(raw, 10);
    if (FONT_SIZES.indexOf(n) >= 0) return n;
  }
  // Upgrade path: the 0.1.x setting was small / medium / large.
  const legacy = String(host.setting("size") || "").trim();
  return LEGACY_SIZES[legacy] || DEFAULT_FONT_SIZE;
}

function resolveColor(presetKey, customKey, fallback) {
  const custom = String(host.setting(customKey) || "").trim();
  if (/^#[0-9a-fA-F]{6}$/.test(custom)) return custom.toUpperCase();
  const preset = String(host.setting(presetKey) || "").trim();
  return COLOR_PRESETS[preset] || fallback;
}

// config reads the plugin settings. host.setting returns "" for unset and
// "true" / "" for a boolean; the helper normalises empty values to defaults.
// Widths are not settings: the helper owns them and persists the width the
// user dragged on each window's edges (lyrics and spectrum separately).
function readConfig() {
  return {
    v: PROTOCOL_VERSION,
    type: "config",
    locked: host.setting("unlock") !== "true",
    fontSize: fontSizeSetting(),
    color: resolveColor("color", "customColor", COLOR_PRESETS.white),
    karaoke: host.setting("karaoke") !== "off",
    fade: host.setting("fade") !== "off",
    spectrum: host.setting("spectrum") === "true",
    spectrumColor: resolveColor("spectrumColor", "spectrumCustomColor", DEFAULT_SPECTRUM_COLOR),
    translation: host.setting("translation") || "",
    lang: host.language(),
  };
}

function writeMsg(msg) {
  const p = proc;
  if (!p) return;
  const line = JSON.stringify(msg) + "\n";
  writeChain = writeChain.then(() => p.write(line)).catch((e) => {
    if (proc === p) {
      proc = null;
      onDead(e);
    }
  });
}

function artistNames(track) {
  if (!track || !Array.isArray(track.artists)) return "";
  return track.artists.map((a) => (a && a.name) || "").filter(Boolean).join(" / ");
}

function sendState(track, playing, position, at, duration) {
  const key = track ? (track.source || "") + ":" + (track.id || "") : "";
  const msg = {
    v: PROTOCOL_VERSION,
    type: "state",
    at: at || Date.now(),
    track: track ? { key, title: track.name || "", artist: artistNames(track) } : null,
    playing: !!playing,
    position: Math.max(0, Math.round(Number(position) || 0)),
  };
  const dur = Number(duration || (track && track.duration) || 0);
  if (dur > 0) msg.duration = Math.round(dur);
  lastState = msg;
  lastPlaying = !!playing;
  writeMsg(msg);
}

function lyricsMsg(snapshot) {
  const s = snapshot || {};
  const l = s.lyrics;
  const msg = { v: PROTOCOL_VERSION, type: "lyrics", loading: !!s.loading };
  if (!l) {
    msg.lines = [];
    return msg;
  }
  if (Array.isArray(l.lines) && l.lines.length > 0) {
    let totalWords = 0;
    msg.lines = l.lines.slice(0, 2000).map((x) => {
      const out = { start: Math.max(0, Math.round(Number(x.start) || 0)), text: truncateCodePoints(String(x.text || ""), MAX_LINE_TEXT) };
      if (Number(x.end) > 0) out.end = Math.round(Number(x.end));
      if (x.translation) out.translation = truncateCodePoints(String(x.translation), MAX_LINE_TEXT);
      if (Array.isArray(x.words) && x.words.length > 0) {
        const words = [];
        for (const w of x.words) {
          if (words.length >= MAX_WORDS_PER_LINE || totalWords >= MAX_WORDS_PER_MESSAGE) break;
          if (!w) continue;
          const start = Math.max(0, Math.round(Number(w.start) || 0));
          const item = { start, text: truncateCodePoints(String(w.text == null ? "" : w.text), MAX_WORD_TEXT) };
          const end = Math.round(Number(w.end) || 0);
          if (end > start) item.end = end;
          words.push(item);
          totalWords++;
        }
        if (words.length > 0) out.words = words;
      }
      return out;
    });
  } else if (l.lrc || l.translation) {
    // Raw LRC goes to the helper, which parses and tests it in Go.
    msg.lrc = String(l.lrc || "");
    if (l.translation) msg.translation = String(l.translation);
  } else {
    msg.lines = [];
  }
  if (l.untimed) msg.untimed = true;
  return fitLyricsMessage(msg);
}

function sendLyrics(snapshot) {
  const msg = lyricsMsg(snapshot);
  lastLyrics = msg;
  writeMsg(msg);
}

function refreshConfig(force) {
  let c;
  try {
    c = readConfig();
  } catch (e) {
    return;
  }
  const json = JSON.stringify(c);
  if (!force && json === lastConfigJson) return;
  lastConfigJson = json;
  lastConfig = c;
  writeMsg(c);
}

function toastOnce(text) {
  if (toastShown) return;
  toastShown = true;
  try { host.ui.toast(text); } catch (e) {}
}

function onDead(reason) {
  if (stopped) return;
  const why = reason && reason.message ? reason.message : String(reason || "");
  console.warn("desktop-lyrics helper stopped: " + why);
  scheduleRetry();
}

function scheduleRetry() {
  if (retryTimer || stopped) return;
  const delay = RETRY_DELAYS[Math.min(attempt, RETRY_DELAYS.length - 1)];
  attempt++;
  retryTimer = setTimeout(() => {
    retryTimer = null;
    start();
  }, delay);
}

async function initialSnapshots() {
  try {
    const st = await host.player.current();
    if (st && proc) sendState(st.track, st.playing, st.position, st.updatedAt, st.duration);
  } catch (e) {
    console.warn("player.current: " + e);
  }
  try {
    const ly = await host.player.lyrics();
    if (ly && proc) sendLyrics(ly);
  } catch (e) {
    console.warn("player.lyrics: " + e);
  }
}

async function start() {
  if (proc || starting || stopped) return;
  if (!platformSupported()) {
    toastOnce("桌面歌词目前只支持 Windows x64 版本。");
    return;
  }
  starting = true;
  try {
    const p = await host.spawn(exePath(), ["--data-dir", host.dataDir]);
    if (stopped) { try { p.kill(); } catch (e) {} return; }
    proc = p;
    starting = false;
    attempt = 0;
    toastShown = false;
    writeChain = Promise.resolve();
    p.wait().then((code) => {
      if (proc === p) {
        proc = null;
        onDead(new Error("helper exited with code " + code));
      }
    }).catch((e) => {
      if (proc === p) {
        proc = null;
        onDead(e);
      }
    });
    refreshConfig(true);
    if (lastState) writeMsg(lastState);
    if (lastLyrics) writeMsg(lastLyrics);
    await initialSnapshots();
  } catch (e) {
    starting = false;
    proc = null;
    console.warn("desktop-lyrics helper did not start: " + e);
    toastOnce("无法启动桌面歌词悬浮窗。请在 设置 → 插件 → 桌面歌词 中开启“允许运行本地程序”，然后重新启用插件。");
    scheduleRetry();
  }
}

function ensureStarted() {
  if (!proc && !starting && !retryTimer) start();
}

// ---- Exported events (called by YesPlayMusic regardless of the track source) ----

export function playback(snapshot) {
  const s = snapshot || {};
  ensureStarted();
  sendState(s.track || null, s.playing, s.position, Date.now(), s.track && s.track.duration);
}

export function lyricsChanged(snapshot) {
  ensureStarted();
  sendLyrics(snapshot);
}

// ---- Timers: settings follow-up and a low-frequency drift resync ----

setInterval(() => {
  refreshConfig(false);
  if (!proc && !starting && !retryTimer) {
    // Only retry after a first attempt: an unsupported platform never starts.
    if (attempt > 0) start();
  }
}, CONFIG_TICK_MS);

setInterval(async () => {
  ticks++;
  if (!proc || !lastPlaying || resyncing) return;
  if (ticks % RESYNC_EVERY_TICKS !== 0) return;
  resyncing = true;
  try {
    const st = await host.player.current();
    if (st && proc && st.playing) {
      sendState(st.track, st.playing, st.position, st.updatedAt, st.duration);
    }
  } catch (e) {
  } finally {
    resyncing = false;
  }
}, CONFIG_TICK_MS);

setTimeout(() => { start(); }, 0);
