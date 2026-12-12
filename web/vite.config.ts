import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { defineConfig } from 'vitest/config'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import { themeScript } from '@nrynss/chaaya/theme'
import manifest from '../corpus/manifest.json' with { type: 'json' }

// Vite only sees the two reviewed model inputs. No directory glob, answer key or Go server.
function loadBook(id: string) {
  const entry = manifest.find((book) => book.id === id)
  if (!entry?.verified || entry.path !== `testdata/stories/${id}.txt`) {
    throw new Error(`Unverified fixture: ${id}`)
  }
  const text = readFileSync(new URL('../' + entry.path, import.meta.url))
  if (createHash('sha256').update(text).digest('hex') !== entry.sha256) {
    throw new Error(`SHA-256 mismatch: ${entry.path}`)
  }
  return { id, title: entry.title, text: text.toString('utf8') }
}

const service = process.env.SAGABREAKER_PROXY ?? 'http://127.0.0.1:8080'

export default defineConfig({
  server: { proxy: { '/works': service, '/questions': service } },
  plugins: [
    svelte(),
    {
      name: 'theme',
      transformIndexHtml: () => [
        { tag: 'script', children: themeScript, injectTo: 'head-prepend' },
      ],
    },
  ],
  define: { __BOOKS__: JSON.stringify(['the-bell-book', 'a-study-in-scarlet'].map(loadBook)) },
  resolve: { conditions: process.env.VITEST ? ['browser'] : undefined },
  test: { environment: 'jsdom', setupFiles: ['./src/setup.ts'] },
})
