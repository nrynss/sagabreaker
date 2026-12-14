import { vi } from 'vitest'
vi.stubGlobal('matchMedia', (query: string) => ({
  matches: false,
  media: query,
  addEventListener: vi.fn(),
  removeEventListener: vi.fn(),
}))

// jsdom here has no localStorage (Node 26's global is unavailable).
// T9.7 remembers the first-open choice per work id, so tests need one.
let available = false
try {
  available = !!window.localStorage
} catch {
  available = false
}
if (!available) {
  const data = new Map<string, string>()
  const memory: Storage = {
    get length() {
      return data.size
    },
    clear: () => data.clear(),
    getItem: (key) => data.get(key) ?? null,
    key: (index) => [...data.keys()][index] ?? null,
    removeItem: (key) => {
      data.delete(key)
    },
    setItem: (key, value) => {
      data.set(key, String(value))
    },
  }
  Object.defineProperty(window, 'localStorage', { value: memory, configurable: true })
}
