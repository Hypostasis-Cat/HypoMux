import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// https://vitejs.dev/config/
export default defineConfig({
  // Only curated resources ship with the UI. Never include legacy or
  // user-created files from the old public/skins directory.
  publicDir: "static",
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  test: { setupFiles: ["./src/testSetup.ts"] },
  plugins: [react(), tailwindcss()],
});
