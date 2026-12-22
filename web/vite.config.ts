import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

const server = "http://127.0.0.1:8080";

export default defineConfig({
  plugins: [react(), tailwindcss()],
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
    proxy: {
      // The server checks Origin, so requests must look like they come from its own address.
      "/api": { target: server, ws: true, changeOrigin: true, headers: { origin: server } },
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["./src/test/setup.ts"],
    // The only styles that a test reads.
    css: { include: [/themes\.css\?raw/] },
    testTimeout: 30_000,
  },
});
