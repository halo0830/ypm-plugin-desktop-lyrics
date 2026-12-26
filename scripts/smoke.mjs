// Starts the built helper with a real stdin pipe and a short, fixed script.
// Usage: node scripts/smoke.mjs [--keep]
import { spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

const exe = path.join(import.meta.dirname, "..", "bin", "windows-x64", "ypm-desktop-lyrics.exe");
const dataDir = mkdtempSync(path.join(tmpdir(), "ypm-lyrics-smoke-"));
const child = spawn(exe, ["--data-dir", dataDir], { stdio: ["pipe", "pipe", "pipe"] });
let stderr = "";
child.stderr.on("data", (d) => { stderr += d; });
child.stdout.on("data", (d) => { process.stdout.write(d); });
const send = (m) => child.stdin.write(JSON.stringify({ v: 1, ...m }) + "\n");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const keep = process.argv.includes("--keep");
const now = Date.now();
send({ type: "config", locked: false, fontSize: 28, color: "#FFD666", karaoke: true, fade: true, spectrum: false, spectrumColor: "#8FD3FF", translation: "both", lang: "zh-CN" });
send({ type: "state", at: now, track: { key: "local:1", title: "晴天", artist: "周杰伦" }, playing: true, position: 12000, duration: 269000 });
send({ type: "lyrics", lines: [{ start: 11000, end: 15500, text: "故事的小黄花", translation: "The little yellow flower of the story" }, { start: 15500, end: 19000, text: "从出生那年就飘着", translation: "Has been floating since the year I was born" }] });
await sleep(1500);
console.log("alive after 1.5s:", child.exitCode === null);
await sleep(5000);
send({ type: "lyrics", lines: [{ start: 11000, end: 15500, text: "故事的小黄花", translation: "The little yellow flower of the story" }, { start: 15500, end: 19000, text: "从出生那年就飘着", translation: "Has been floating since the year I was born" }] });
await sleep(2000);
console.log("after 19.5s lyric 2 should show; alive:", child.exitCode === null);
if (keep) { console.log("keeping") ; } else {
  child.stdin.end();
  const code = await new Promise((r) => child.on("exit", r));
  console.log("exit code:", code);
  console.log("stderr:", stderr.slice(0, 2000));
}
