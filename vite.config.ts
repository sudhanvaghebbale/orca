import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// The Hono API listens on :3000 (see .env.example). In dev, Vite serves the SPA
// and forwards /api to it, so the browser only ever talks to one origin.
export default defineConfig({
  plugins: [react()],
  server: {
    proxy: { '/api': 'http://localhost:3000' },
  },
})
