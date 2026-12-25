import { readdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { extname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const distDir = fileURLToPath(new URL("../dist", import.meta.url));
const compressible = new Set([
  ".css",
  ".html",
  ".ico",
  ".js",
  ".json",
  ".mjs",
  ".svg",
  ".txt",
  ".wasm",
  ".webmanifest",
  ".xml",
]);

function compressDir(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      compressDir(full);
      continue;
    }
    if (!entry.isFile() || entry.name === ".gitkeep" || entry.name.endsWith(".gz")) {
      continue;
    }
    if (!compressible.has(extname(entry.name).toLowerCase())) {
      continue;
    }
    const raw = readFileSync(full);
    const gz = gzipSync(raw, { level: 9 });
    if (gz.length < raw.length) {
      writeFileSync(`${full}.gz`, gz);
      unlinkSync(full);
    }
  }
}

compressDir(distDir);
