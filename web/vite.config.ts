import { defineConfig } from 'vite'
import { tanstackStart } from '@tanstack/react-start/plugin/vite'
import tailwindcss from '@tailwindcss/vite'
import viteReact from '@vitejs/plugin-react'

const backendUrl = process.env.GITLY_API_URL || 'http://127.0.0.1:8080'

export default defineConfig({
  resolve: {
    tsconfigPaths: true,
  },
  plugins: [
    tailwindcss(),
    tanstackStart({
      server: {
        build: {
          inlineCss: true,
        },
      },
    }),
    viteReact(),
  ],
  server: {
    host: '127.0.0.1',
    port: 3000,
    proxy: {
      '/api': {
        target: backendUrl,
        changeOrigin: false,
      },
      '^/[^/]+/[^/]+(?:\\.git(?:/.*)?|/(?:info/refs|git-upload-pack|git-receive-pack))$': {
        target: backendUrl,
        changeOrigin: false,
      },
    },
  },
})
