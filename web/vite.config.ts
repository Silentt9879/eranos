import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// While developing, Vite serves the app at http://127.0.0.1:5173 and passes
// /api on to the Go server, which must be running at :8080. For production,
// "npm run build" writes the app to dist/, which the Go server serves.
export default defineConfig({
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    proxy: { "/api": "http://127.0.0.1:8080" },
  },
  test: {
    environment: "jsdom",
    restoreMocks: true,
  },
});
