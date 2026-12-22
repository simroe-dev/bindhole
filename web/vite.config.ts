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
        loadEnv(mode, ".", "BINDHOLE_").BINDHOLE_API || "http://localhost:8087",
    },
  },
  build: {
    // The Content-Security-Policy of the engine does not allow data: URLs.
    assetsInlineLimit: 0,
    // Vue and the others want their licence in every copy, and bindholed is one.
    license: { fileName: "licenses.md" },
  },
  test: {
    environment: "happy-dom",
    restoreMocks: true,
    unstubGlobals: true,
  },
}));
