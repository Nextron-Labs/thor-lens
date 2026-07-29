import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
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
