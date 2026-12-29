import { defineConfig } from "vitest/config";
import { existsSync, readFileSync } from "node:fs";
import { availableParallelism } from "node:os";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { productInfo } from "./src/product.ts";

// Keep the release notes usable offline without shipping the full history
// or granting the development server access to the repository root.
function releaseNotes(suffix = "") {
  const file = new URL(`../../.github/release-notes/v${productInfo.version}${suffix}.md`, import.meta.url);
  return existsSync(file) ? readFileSync(file, "utf8").trim() : "";
}

// https://vitejs.dev/config/
export default defineConfig({
  define: {
    __CURRENT_RELEASE_NOTES__: JSON.stringify({ zh: releaseNotes(), en: releaseNotes(".en") }),
  },
  // Only curated resources ship with the UI. Never include legacy or
  // user-created files from the old public/skins directory.
  publicDir: "static",
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  test: {
    setupFiles: ["./src/testSetup.ts"],
    // Each UI worker loads jsdom and HeroUI. Avoid paging on many-core hosts.
    maxWorkers: Math.min(4, availableParallelism()),
  },
  plugins: [react(), tailwindcss()],
});
