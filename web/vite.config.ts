import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { docsMeta } from './docs-meta-plugin'

// In development, API calls are proxied to an EasyManager instance:
//   EASYMANAGER_API=https://<host>:8443 npm run dev
const target = process.env.EASYMANAGER_API ?? 'https://127.0.0.1:8443'

export default defineConfig({
  plugins: [react(), tailwindcss(), docsMeta()],
  resolve: {
    alias: [
      { find: '@', replacement: '/src' },
      { find: /^monaco-editor$/, replacement: fileURLToPath(new URL('./src/components/monaco/monaco-slim.js', import.meta.url)) },
    ],
  },
  server: {
    proxy: {
      '/api': { target, changeOrigin: true, secure: false, ws: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 6000,
    rollupOptions: {
      output: {
        // Monaco and the editor's own code in one lazy chunk. Only the
        // packages themselves: "@monaco-editor/react" would drag React in
        // and make the index chunk load the whole editor up front. Of our
        // own code only monaco-slim.js (the monaco-editor alias): the rest
        // of components/monaco imports React, @monaco-editor/react and
        // lib/api, which Rollup would then move into this chunk too, and
        // the index chunk would preload all 4 MB for them.
        // Vite's preload helper and Rollup's CommonJS helpers get their
        // own small chunk: left alone, Rollup puts them in the first chunk
        // that uses them (monaco), and every page imports it from there.
        manualChunks: (id) =>
          id.includes('vite/preload-helper') || id.includes('commonjsHelpers')
            ? 'runtime'
            : /\/node_modules\/monaco-editor\//.test(id) ||
          id.includes('/src/components/monaco/monaco-slim')
            ? 'monaco'
            : undefined,
      },
    },
  },
  worker: { format: 'es' },
})
