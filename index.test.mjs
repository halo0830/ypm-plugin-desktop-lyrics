// Development-only tests for index.js. Run with Node 20+: node index.test.mjs
// The real plugin runs in YesPlayMusic's QuickJS host; here a fake host
// records what the plugin would send to the companion program.
import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";
import path from "node:path";

const entry = pathToFileURL(path.join(import.meta.dirname, "index.js")).href;
let instance = 0;

function makeHost(opts = {}) {
  const host = {
    platform: opts.platform || "windows",
    arch: opts.arch || "amd64",
    dataDir: "C:/tmp/ypm-data",
    settings: { unlock: "", fontSize: "", color: "", customColor: "", translation: "", karaoke: "", fade: "", spectrum: "", spectrumColor: "", spectrumCustomColor: "", ...(opts.settings || {}) },
    toasts: [],
    spawns: [],
    currentCalls: 0,
    lyricsCalls: 0,
    failSpawns: opts.failSpawns || 0,
    state: opts.state || { track: { source: "local", id: "1", name: "Song", artists: [{ name: "A" }, { name: "B" }], duration: 200000 }, playing: true, position: 1000, duration: 200000, updatedAt: Date.now() },
    lyricSnapshot: opts.lyricSnapshot || { track: null, loading: false, lyrics: { lines: [{ start: 0, end: 1000, text: "Hello", translation: "你好" }, { start: 1000, text: "World" }] } },
  };
  host.setting = (k) => host.settings[k] ?? "";
  host.language = () => "zh-CN";
  host.ui = { toast: (t) => host.toasts.push(t) };
  host.player = {
    current: async () => { host.currentCalls++; return host.state; },
    lyrics: async () => { host.lyricsCalls++; return host.lyricSnapshot; },
  };
  host.spawn = async (cmd, args) => {
    if (host.failSpawns > 0) { host.failSpawns--; throw new Error("not allowed"); }
    const proc = {
      cmd, args, written: [], killed: false, exitCode: null,
      waiters: [],
      write(text) { this.written.push(text); return Promise.resolve(); },
      kill() { this.killed = true; this.exit(1); },
      exit(code = 0) { if (this.exitCode !== null) return; this.exitCode = code; for (const r of this.waiters) r(code); },
      wait() { if (this.exitCode !== null) return Promise.resolve(this.exitCode); return new Promise((r) => this.waiters.push(r)); },
      errorOutput() { return ""; },
    };
    host.spawns.push(proc);
    return proc;
  };
  return host;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(fn, ms = 3000) { const t0 = Date.now(); while (Date.now() - t0 < ms) { if (fn()) return; await sleep(20); } throw new Error("condition not met in " + ms + "ms"); }
const msgs = (proc) => proc.written.map((l) => JSON.parse(l.trim()));
const clear = () => { for (const h of hosts) hostReset(h); };
const hosts = [];
function hostReset() {}

async function load(opts) {
  const host = makeHost(opts);
  hosts.push(host);
  globalThis.host = host;
  const mod = await import(entry + "?i=" + (++instance));
  return { host, mod };
}

const cases = [];
function test(name, fn) { cases.push({ name, fn }); }

test("starts the helper with the arch-specific path and data dir, and sends config + snapshots", async () => {
  const { host } = await load({ arch: "x64" });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "lyrics"));
  const p = host.spawns[0];
  assert.equal(p.cmd, "bin/windows-x64/ypm-desktop-lyrics.exe");
  assert.deepEqual(p.args, ["--data-dir", "C:/tmp/ypm-data"]);
  const all = msgs(p);
  const cfg = all.find((m) => m.type === "config");
  assert.equal(cfg.v, 1); assert.equal(cfg.locked, true); assert.equal(cfg.fontSize, 28); assert.equal(cfg.color, "#FFFFFF"); assert.equal(cfg.lang, "zh-CN");
  assert.equal(cfg.karaoke, true); assert.equal(cfg.fade, true); assert.equal(cfg.spectrum, false); assert.equal(cfg.spectrumColor, "#8FD3FF"); assert.equal("spectrumWidth" in cfg, false);
  assert.equal("width" in cfg, false); assert.equal("size" in cfg, false);
  const st = all.find((m) => m.type === "state");
  assert.equal(st.track.key, "local:1"); assert.equal(st.track.artist, "A / B"); assert.equal(st.playing, true); assert.equal(st.position, 1000); assert.equal(st.duration, 200000);
  const ly = all.find((m) => m.type === "lyrics");
  assert.equal(ly.lines.length, 2); assert.equal(ly.lines[0].translation, "你好"); assert.equal(ly.lines[1].end, undefined);
});

test("forwards playback and lyricsChanged events, and sends raw LRC when lines are absent", async () => {
  const { host, mod } = await load();
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).length >= 3);
  const p = host.spawns[0];
  mod.playback({ track: { source: "s", id: "9", name: "T", artists: [{ name: "X" }], duration: 5000 }, playing: false, position: 42 });
  await until(() => msgs(p).some((m) => m.type === "state" && m.track && m.track.key === "s:9"));
  const st = msgs(p).filter((m) => m.type === "state" && m.track && m.track.key === "s:9").pop();
  assert.equal(st.playing, false); assert.equal(st.position, 42); assert.equal(st.duration, 5000); assert.ok(st.at > 0);
  mod.playback({ track: null, playing: false, position: 0 });
  await until(() => msgs(p).some((m) => m.type === "state" && m.track === null));
  mod.lyricsChanged({ track: null, loading: false, lyrics: { lrc: "[00:01.00]Hi", translation: "[00:01.00]嗨" } });
  await until(() => msgs(p).some((m) => m.type === "lyrics" && m.lrc));
  const raw = msgs(p).filter((m) => m.type === "lyrics" && m.lrc).pop();
  assert.equal(raw.lines, undefined); assert.equal(raw.translation, "[00:01.00]嗨");
  mod.lyricsChanged({ track: null, loading: true, lyrics: null });
  await until(() => msgs(p).some((m) => m.type === "lyrics" && m.loading === true));
});

test("fade setting defaults on and off maps to false without touching karaoke", async () => {
  const { host } = await load({ settings: { fade: "off", karaoke: "" } });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "config"));
  let cfg = msgs(host.spawns[0]).find((m) => m.type === "config");
  assert.equal(cfg.fade, false); assert.equal(cfg.karaoke, true);
  host.settings.fade = "";
  await until(() => msgs(host.spawns[0]).some((m) => m.type === "config" && m.fade === true));
  cfg = msgs(host.spawns[0]).filter((m) => m.type === "config").pop();
  assert.equal(cfg.fade, true);
});

test("settings changes are sent once, only when they differ", async () => {
  const { host } = await load();
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "config"));
  const p = host.spawns[0];
  const before = msgs(p).filter((m) => m.type === "config").length;
  await sleep(1600);
  assert.equal(msgs(p).filter((m) => m.type === "config").length, before);
  host.settings.unlock = "true"; host.settings.fontSize = "34"; host.settings.color = "pink"; host.settings.translation = "original";
  await until(() => msgs(p).some((m) => m.type === "config" && m.locked === false && m.fontSize === 34));
  await sleep(1600);
  const after = msgs(p).filter((m) => m.type === "config");
  assert.equal(after.length, before + 1);
  assert.equal(after.at(-1).color, "#FF8FAB"); assert.equal(after.at(-1).translation, "original");
  assert.equal("width" in after.at(-1), false);
});

test("font size and color settings map to the protocol, with legacy and invalid fallbacks", async () => {
  const { host } = await load({ settings: { fontSize: "18", color: "blue" } });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "config"));
  const p = host.spawns[0];
  let cfg = msgs(p).find((m) => m.type === "config");
  assert.equal(cfg.fontSize, 18); assert.equal(cfg.color, "#8FD3FF");
  host.settings.color = "green"; host.settings.customColor = "#a1b2c3";
  await until(() => msgs(p).some((m) => m.type === "config" && m.color === "#A1B2C3"));
  host.settings.customColor = "nope"; host.settings.color = "orange";
  await until(() => msgs(p).some((m) => m.type === "config" && m.color === "#FF9E64"));
  // invalid preset falls back to white; all offered sizes map through as numbers
  host.settings.customColor = ""; host.settings.color = "bogus";
  await until(() => msgs(p).some((m) => m.type === "config" && m.color === "#FFFFFF"));
  for (const size of [18, 20, 22, 24, 26, 28, 30, 32, 34, 36]) {
    host.settings.fontSize = String(size);
    await until(() => msgs(p).some((m) => m.type === "config" && m.fontSize === size));
  }
});

test("legacy 0.1.x size setting maps to 20 / 28 / 36", async () => {
  const { host } = await load({ settings: { size: "small" } });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "config"));
  const p = host.spawns[0];
  assert.equal(msgs(p).find((m) => m.type === "config").fontSize, 20);
  host.settings.size = "large";
  await until(() => msgs(p).some((m) => m.type === "config" && m.fontSize === 36));
  host.settings.size = "medium";
  await until(() => msgs(p).some((m) => m.type === "config" && m.fontSize === 28));
});

test("lyrics words are forwarded with spaces, bounded per line and per message", async () => {
  const words = [{ start: 0, end: 300, text: " Hello " }, { start: 300, end: 600, text: "world" }, { start: 600, text: "!" }];
  const many = Array.from({ length: 300 }, (_, i) => ({ start: i * 10, end: i * 10 + 5, text: "字" }));
  const { host, mod } = await load({ lyricSnapshot: { loading: false, lyrics: { lines: [
    { start: 0, end: 1000, text: " Hello world!", translation: "你好世界", words },
    { start: 1000, end: 2000, text: "x", words: many },
  ] } } });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "lyrics" && m.lines && m.lines.length === 2));
  const ly = msgs(host.spawns[0]).filter((m) => m.type === "lyrics" && m.lines && m.lines.length === 2).pop();
  assert.deepEqual(ly.lines[0].words, [{ start: 0, end: 300, text: " Hello " }, { start: 300, end: 600, text: "world" }, { start: 600, text: "!" }]);
  assert.equal(ly.lines[1].words.length, 256);
  mod.lyricsChanged({ loading: false, lyrics: { lines: [{ start: 0, text: "a", words: [] }] } });
  await until(() => msgs(host.spawns[0]).some((m) => m.type === "lyrics" && m.lines && m.lines[0].text === "a"));
  const empty = msgs(host.spawns[0]).filter((m) => m.type === "lyrics" && m.lines && m.lines[0].text === "a").pop();
  assert.equal("words" in empty.lines[0], false);
});

test("karaoke and spectrum settings are independent and spectrum has its own color", async () => {
  const { host } = await load({ settings: { karaoke: "off", spectrum: "true", spectrumColor: "pink" } });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "config"));
  const p = host.spawns[0];
  let cfg = msgs(p).find((m) => m.type === "config");
  assert.equal(cfg.karaoke, false); assert.equal(cfg.spectrum, true); assert.equal(cfg.spectrumColor, "#FF8FAB"); assert.equal("spectrumWidth" in cfg, false);
  host.settings.color = "orange"; host.settings.customColor = "";
  await until(() => msgs(p).some((m) => m.type === "config" && m.color === "#FF9E64"));
  cfg = msgs(p).filter((m) => m.type === "config").pop();
  assert.equal(cfg.spectrumColor, "#FF8FAB");
  host.settings.spectrumCustomColor = "#a1b2c3"; host.settings.spectrum = "";
  await until(() => msgs(p).some((m) => m.type === "config" && m.spectrumColor === "#A1B2C3" && m.spectrum === false));
  host.settings.spectrumCustomColor = "bad"; host.settings.spectrumColor = "green";
  await until(() => msgs(p).some((m) => m.type === "config" && m.spectrumColor === "#8FE3C0"));
  cfg = msgs(p).filter((m) => m.type === "config").pop();
  assert.equal("spectrumWidth" in cfg, false);
  assert.equal(cfg.karaoke, false); assert.equal(cfg.color, "#FF9E64");
});

test("an unexpected helper exit is retried with backoff and the last state is replayed", async () => {
  const { host } = await load();
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).length >= 3);
  host.spawns[0].exit(3);
  await until(() => host.spawns.length === 2, 2500);
  const p2 = host.spawns[1];
  await until(() => msgs(p2).some((m) => m.type === "state"));
  assert.ok(msgs(p2).some((m) => m.type === "config"));
});

test("a refused spawn shows one toast and retries", async () => {
  const { host } = await load({ failSpawns: 1 });
  await until(() => host.toasts.length === 1);
  assert.match(host.toasts[0], /允许运行本地程序/);
  await until(() => host.spawns.length === 1, 3000);
  assert.equal(host.spawns.length, 1);
});

test("many events never start a second helper", async () => {
  const { host, mod } = await load();
  await until(() => host.spawns.length === 1);
  for (let i = 0; i < 20; i++) mod.playback({ track: null, playing: false, position: 0 });
  await sleep(300);
  assert.equal(host.spawns.length, 1);
});

test("non-Windows platforms do not spawn and say so once", async () => {
  const { host } = await load({ platform: "linux", arch: "amd64" });
  await until(() => host.toasts.length === 1);
  await sleep(300);
  assert.equal(host.spawns.length, 0);
});

test("Windows ARM64 is unsupported: no helper is started and x64-only is reported once", async () => {
  const { host } = await load({ platform: "windows", arch: "arm64" });
  await until(() => host.toasts.length === 1);
  await sleep(400);
  assert.equal(host.spawns.length, 0);
  assert.equal(host.toasts.length, 1);
  assert.match(host.toasts[0], /x64/);
});

test("lyrics payload is capped by code points and the UTF-8 byte budget", async () => {
  const { host, mod } = await load({ lyricSnapshot: { loading: false, lyrics: { lines: [] } } });
  await until(() => host.spawns.length === 1 && msgs(host.spawns[0]).some((m) => m.type === "lyrics" && m.lines));
  const p = host.spawns[0];
  const emoji = "😀";
  mod.lyricsChanged({ loading: false, lyrics: { lines: [{ start: 0, end: 1000, text: emoji.repeat(600), translation: emoji.repeat(600), words: [{ start: 0, end: 1000, text: emoji.repeat(250) }] }] } });
  await until(() => msgs(p).some((m) => m.type === "lyrics" && m.lines && m.lines.length === 1 && [...m.lines[0].text].length === 500));
  const capped = msgs(p).filter((m) => m.type === "lyrics" && m.lines && m.lines.length === 1 && [...m.lines[0].text].length === 500).pop();
  assert.equal([...capped.lines[0].translation].length, 500);
  assert.equal([...capped.lines[0].words[0].text].length, 200);
  assert.equal(capped.lines[0].text, emoji.repeat(500));

  const bigLines = Array.from({ length: 2000 }, (_, i) => ({
    start: i * 1000,
    end: (i + 1) * 1000,
    text: "字".repeat(500),
    translation: "译".repeat(500),
    words: Array.from({ length: 100 }, () => ({ start: i * 1000, end: i * 1000 + 500, text: "词".repeat(200) })),
  }));
  mod.lyricsChanged({ loading: false, lyrics: { lines: bigLines } });
  await until(() => msgs(p).some((m) => m.type === "lyrics" && m.lines && m.lines.length > 1 && m.lines[0].text.length === 500));
  const big = msgs(p).filter((m) => m.type === "lyrics" && m.lines && m.lines.length > 1 && m.lines[0].text.length === 500).pop();
  const bigBytes = new TextEncoder().encode(JSON.stringify(big)).length;
  assert.ok(bigBytes <= 8 * 1024 * 1024, "lyrics message is " + bigBytes + " bytes");
  assert.ok(big.lines.length > 0);
  assert.ok(big.lines.every((line) => !("words" in line)), "oversized message should drop word timings first");

  mod.lyricsChanged({ loading: false, lyrics: { lrc: "a".repeat(9 * 1024 * 1024) + "中", translation: "译".repeat(1000) } });
  await until(() => msgs(p).some((m) => m.type === "lyrics" && m.lrc && m.lrc.length > 0 && m.lrc.length < 9 * 1024 * 1024));
  const largeLrc = msgs(p).filter((m) => m.type === "lyrics" && m.lrc).pop();
  const lrcBytes = new TextEncoder().encode(JSON.stringify(largeLrc)).length;
  assert.ok(lrcBytes <= 8 * 1024 * 1024, "LRC message is " + lrcBytes + " bytes");
  assert.equal("translation" in largeLrc, false);
});

let failed = 0;
for (const c of cases) {
  try { await c.fn(); console.log("ok -", c.name); }
  catch (e) { failed++; console.error("FAIL -", c.name, "\n", e); }
}
console.log(failed ? failed + " failed" : "all passed");
process.exit(failed ? 1 : 0);
