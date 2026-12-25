import tailwindcss from "@tailwindcss/vite";
import vue from "@vitejs/plugin-vue";
import { loadEnv } from "vite";
import { defineConfig } from "vitest/config";

export default defineConfig(({ mode }) => ({
  plugins: [vue(), tailwindcss()],
  server: {
    strictPort: true, // the Makefile publishes this one port
    proxy: {
      "/api":
        loadEnv(mode, ".", "BINDHOLE_").BINDHOLE_API || "http://localhost:8080",
    },
  },
  build: {
    // The Content-Security-Policy of the engine does not allow data: URLs.
    assetsInlineLimit: 0,
    // Vue and the rest want their licence in each copy, as bindholed is one.
    license: { fileName: "licenses.md" },
  },
  test: {
    environment: "happy-dom",
    // tests/real needs a server, which `make e2e` has.
    include: [mode === "real" ? "tests/real/*.test.ts" : "tests/*.test.ts"],
    fileParallelism: mode !== "real", // as those share the server
    env: loadEnv(mode, ".", "BINDHOLE_"),
    // The page comes from that server, so that requests and cookies work as in
    // a browser.
    environmentOptions: {
      happyDOM: { url: loadEnv(mode, ".", "BINDHOLE_").BINDHOLE_SERVER },
    },
    restoreMocks: true,
    unstubGlobals: true,
  },
}));
