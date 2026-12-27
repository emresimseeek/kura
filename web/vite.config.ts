import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { defineConfig } from "vitest/config";

const server = "http://127.0.0.1:8080";

// Tests run where the day is another one than in UTC for some hours, half an hour counts and clocks
// change. Workers take it over from here.
if (process.env.VITEST) process.env.TZ = "America/St_Johns";

/** Tells public/theme.js the files of the fonts for texts, because their names have a hash. */
function fontFiles(): Plugin {
  return {
    name: "font-files",
    apply: "build",
    transformIndexHtml: {
      order: "post",
      handler(html, { bundle = {} }) {
        const fonts: Record<string, Record<string, string>> = {};
        for (const file of Object.values(bundle)) {
          if (file.type !== "asset") continue;
          for (const name of file.names) {
            const found = /^(.+?)-(latin|latin-ext)-wght-normal\.woff2$/.exec(name);
            if (!found?.[1] || !found[2] || found[1].endsWith("-mono")) continue;
            fonts[found[1]] = { ...fonts[found[1]], [found[2]]: `/${file.fileName}` };
          }
        }
        const script = '<script src="/theme.js"';
        if (!html.includes(script)) throw new Error("theme.js is not in index.html");
        return html.replace(script, `${script} data-fonts='${JSON.stringify(fonts)}'`);
      },
    },
  };
}

/**
 * Names the build in index.html, where the server and the page read it. The name comes from the
 * files, so the same code gives the same one everywhere and any change in the app another one.
 */
function buildName(): Plugin {
  return {
    name: "build-name",
    apply: "build",
    transformIndexHtml: {
      order: "post",
      handler(html, { bundle = {} }) {
        const hash = createHash("sha256").update(html);
        // Their names have a hash of what is in them.
        for (const name of Object.keys(bundle).sort()) hash.update(name);
        hash.update(readFileSync(new URL("./public/theme.js", import.meta.url)));
        const content = hash.digest("hex").slice(0, 16);
        return [{ tag: "meta", attrs: { name: "app-build", content }, injectTo: "head" }];
      },
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), fontFiles(), buildName()],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
      // Not installed, see pnpm-workspace.yaml.
      "elkjs/lib/elk.bundled.js": fileURLToPath(
        new URL("./src/components/editor/no-elk.ts", import.meta.url),
      ),
    },
  },
  build: {
    rolldownOptions: {
      output: {
        // Changes less often than the app, so browsers keep it after an update.
        codeSplitting: {
          groups: [
            {
              name: "vendor",
              test: /node_modules\/(?:react|react-dom|scheduler|@tanstack\/(?!react-virtual|virtual)[^/]+|sonner|cn)\//,
            },
          ],
        },
      },
    },
  },
  server: {
    // Vitest's fsModuleCache adds only the clean file path to safeModulePaths (without ?raw),
    // so docs/ must be in fs.allow during tests or docs/api.md?raw can fail with Denied ID.
    ...(process.env.VITEST
      ? {
          fs: {
            allow: [
              fileURLToPath(new URL(".", import.meta.url)),
              fileURLToPath(new URL("../docs", import.meta.url)),
            ],
          },
        }
      : {}),
    proxy: {
      // The server checks Origin, so requests must look like they come from its own address.
      "/api": { target: server, ws: true, changeOrigin: true, headers: { origin: server } },
      "/s/": { target: server, changeOrigin: true },
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["./src/test/setup.ts"],
    // The only styles that tests read.
    css: { include: [/(?:themes|fonts)\.css\?raw/] },
    testTimeout: 30_000,
  },
});
