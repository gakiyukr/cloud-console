import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('.', import.meta.url))

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: [
      { find: /^next\/link$/, replacement: path.resolve(root, 'src/shims/next-link.tsx') },
      { find: /^next\/navigation$/, replacement: path.resolve(root, 'src/shims/next-navigation.ts') },
      { find: /^next\/script$/, replacement: path.resolve(root, 'src/shims/next-script.tsx') },
      { find: /^@\/server\/utils\/validate\.js$/, replacement: path.resolve(root, 'src/lib/validate.js') },
      { find: '@', replacement: path.resolve(root, 'src') },
    ],
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
})
