import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    // The starter servers live one level up and are tested from here, so vite
    // has to be allowed to read outside its own root.
    fs: { allow: [".."] },
    // Proxy the API in development so the browser makes same-origin requests.
    // Avoids CORS entirely during development and means the production build —
    // served behind one origin — uses the identical relative URLs.
    proxy: {
      "/api": { target: "http://127.0.0.1:8080", changeOrigin: true },
      "/ws": { target: "ws://127.0.0.1:8080", ws: true },
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    // The starter servers live outside src but are checked here: they have to
    // reproduce the arena's signature scheme byte for byte, and a starter that
    // has quietly drifted is worse than no starter at all.
    include: ["src/**/*.test.ts?(x)", "../starters/**/*.test.ts"],
  },
});
