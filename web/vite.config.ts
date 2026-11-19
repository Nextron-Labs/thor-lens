import { readFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The version the UI shows. `make build-release` sets THORLENS_VERSION to the
// version it builds into the binary. Other builds show the release line from
// internal/version/VERSION, which the binary embeds too.
const appVersion =
  process.env.THORLENS_VERSION?.trim() ||
  readFileSync(new URL('../internal/version/VERSION', import.meta.url), 'utf8').trim()

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  define: {
    __THORLENS_VERSION__: JSON.stringify(appVersion),
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8080',
        // Keep the browser's Host: the server refuses a request whose Origin
        // is not its own scheme and Host.
        changeOrigin: false,
      },
    },
  },
  build: {
    // Build directly into the Go package so release binaries always embed the
    // same React application that was just compiled. Keeping a second
    // web/dist tree made local checkouts work while standalone binaries fell
    // back to the legacy UI. Git ignores this directory. emptyOutDir clears
    // only it, never the committed internal/server/static/placeholder/ page
    // that a binary built without the UI serves.
    outDir: '../internal/server/static/dist',
    emptyOutDir: true,
    // Every asset is a file. Vite would write a small one, such as a font
    // subset of 2 kB, into the stylesheet as a data: URI, which the page's
    // Content-Security-Policy (default-src 'self') refuses to load.
    assetsInlineLimit: 0,
    rollupOptions: {
      output: {
        // Rolldown (used by Vite 8) only supports the function form of
        // manualChunks. Keep the existing vendor groups while using that API.
        manualChunks(id) {
          if (id.includes('/node_modules/react/') || id.includes('/node_modules/react-dom/')) {
            return 'vendor-react'
          }
          if (id.includes('/node_modules/@mantine/')) {
            return 'vendor-mantine'
          }
          if (id.includes('/node_modules/@tabler/icons-react/')) {
            return 'vendor-icons'
          }
        },
      },
    },
  },
})
