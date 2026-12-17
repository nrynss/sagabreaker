#!/usr/bin/env node
/**
 * Real-browser layout audit for the storyline chart.
 *
 *   node scripts/layout-audit.mjs [--json out.json] [--port 5199]
 *
 * Starts a throwaway Vite harness, renders a dense synthetic storyline
 * in Chromium at 1440, 641, 640 and 390 px (the minor band collapsed and
 * expanded where it exists), and checks, with real fonts and layout:
 *
 *   - document scrollWidth === viewport width (no horizontal overflow)
 *   - the minor band's list never scrolls horizontally
 *   - no two SVG text boxes overlap
 *   - every SVG text box sits inside the SVG
 *   - every gutter name is level with the row of its own line's
 *     leftmost point (the Bell Book and the dense case)
 *
 * Prints the JSON report to stdout, and to --json when given. Exits 1
 * when any check fails. Needs `npm ci` in web/ (Playwright and a
 * Chromium download); vitest+jsdom cannot measure real text boxes.
 */
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import { chromium } from 'playwright'

const webRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const args = process.argv.slice(2)
const argValue = (name, fallback) => {
  const at = args.indexOf(name)
  return at >= 0 && args[at + 1] ? args[at + 1] : fallback
}
const port = Number(argValue('--port', '5199'))
const jsonPath = argValue('--json', '')
const harnessDir = join(webRoot, 'audit-harness')

// `fixture: 'bell'` is the small Bell Book fixture, where several
// characters share rows and enter at different scenes; the dense
// fixture has every visible lane on its own row at the left edge.
const CASES = [
  { width: 1440, expand: false },
  { width: 1440, expand: false, fixture: 'bell' },
  { width: 641, expand: false },
  { width: 640, expand: false },
  { width: 640, expand: true },
  { width: 390, expand: false },
  { width: 390, expand: false, fixture: 'bell' },
  { width: 390, expand: true },
]

function writeHarness() {
  mkdirSync(harnessDir, { recursive: true })
  writeFileSync(
    join(harnessDir, 'index.html'),
    '<!doctype html><html lang="en"><head><meta charset="UTF-8"/>' +
      '<meta name="viewport" content="width=device-width,initial-scale=1"/>' +
      '<title>Storyline layout audit</title></head><body><div id="app"></div>' +
      '<script type="module" src="./main.ts"></script></body></html>',
  )
  writeFileSync(
    join(harnessDir, 'main.ts'),
    `import '@fontsource-variable/dm-sans/index.css'\n` +
      `import '@fontsource-variable/source-serif-4/index.css'\n` +
      `import { mount } from 'svelte'\n` +
      `import Audit from './Audit.svelte'\n` +
      `import '../src/style.css'\n` +
      `mount(Audit, { target: document.getElementById('app')! })\n`,
  )
  writeFileSync(
    join(harnessDir, 'Audit.svelte'),
    `<script lang="ts">
  import Storyline from '../src/lib/atlas/storyline/Storyline.svelte'
  import { denseStorylineData, fixtureStorylineData } from '../src/lib/atlas/storyline/fixtures'

  const params = new URLSearchParams(location.search)
  const cast = Number(params.get('cast') ?? 40)
  const scenes = Number(params.get('scenes') ?? 12)
  const data = params.get('fixture') === 'bell' ? fixtureStorylineData() : denseStorylineData(cast, scenes)
</script>

<main class="audit-page">
  <Storyline data={data} />
</main>

<style>
  :global(body) {
    background: var(--ground);
    color: var(--text);
  }
  .audit-page {
    width: min(100% - 32px, 836px);
    margin: 0 auto;
    padding: 20px 0 40px;
  }
</style>
`,
  )
}

function measureInPage() {
  const svg = document.querySelector('.storyline .chart-wrap svg')
  if (!svg) throw new Error('storyline svg missing')
  const box = svg.getBoundingClientRect()
  const viewBox = (svg.getAttribute('viewBox') ?? '').split(/\s+/).map(Number)
  const texts = [...svg.querySelectorAll('text')].map((el) => {
    const rect = el.getBoundingClientRect()
    return {
      text: (el.textContent ?? '').trim(),
      left: rect.left,
      right: rect.right,
      top: rect.top,
      bottom: rect.bottom,
    }
  })
  const overlaps = []
  for (let i = 0; i < texts.length; i++)
    for (let j = i + 1; j < texts.length; j++) {
      const a = texts[i]
      const b = texts[j]
      const w = Math.min(a.right, b.right) - Math.max(a.left, b.left)
      const h = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top)
      if (w > 1 && h > 1) overlaps.push({ a: a.text, b: b.text, w: Math.round(w), h: Math.round(h) })
    }
  const outside = texts.filter(
    (t) =>
      t.left < box.left - 1 ||
      t.right > box.right + 1 ||
      t.top < box.top - 1 ||
      t.bottom > box.bottom + 1,
  )
  // Every gutter name must be level with its own line's row. Gutter
  // labels and lane points carry data-character; a line's leftmost
  // point is where it enters, and the gutter places the name at that
  // point's row. A pushed-apart name lands on a neighbour's row and
  // shows up here as a mismatch.
  const gutterLabels = [...svg.querySelectorAll('text.lane-label')].map((el) => {
    const rect = el.getBoundingClientRect()
    return {
      character: el.getAttribute('data-character') ?? '',
      text: (el.textContent ?? '').trim(),
      centerY: (rect.top + rect.bottom) / 2,
    }
  })
  const leftmostPoint = new Map()
  for (const el of svg.querySelectorAll('circle[data-character]')) {
    const rect = el.getBoundingClientRect()
    const id = el.getAttribute('data-character')
    const point = { x: (rect.left + rect.right) / 2, y: (rect.top + rect.bottom) / 2 }
    const prior = leftmostPoint.get(id)
    if (!prior || point.x < prior.x) leftmostPoint.set(id, point)
  }
  // Half a compact row is ~11px and the baseline offset is ~1px, so
  // 8px catches a name on another row without flagging text metrics.
  const ROW_TOLERANCE = 8
  const gutterMismatches = gutterLabels.flatMap((label) => {
    const point = leftmostPoint.get(label.character)
    if (!point) return [{ ...label, reason: 'no lane point' }]
    const delta = Math.abs(label.centerY - point.y)
    if (delta <= ROW_TOLERANCE) return []
    return [{ ...label, lineY: Math.round(point.y), delta: Math.round(delta) }]
  })
  const band = document.querySelector('.minor-list')
  const bandBox = band?.getBoundingClientRect()
  return {
    viewport: innerWidth,
    scrollWidth: document.documentElement.scrollWidth,
    band: band
      ? {
          scrollWidth: band.scrollWidth,
          clientWidth: band.clientWidth,
          right: Math.round(bandBox.right),
          viewportRight: innerWidth,
        }
      : null,
    viewBox,
    svgWidth: Math.round(box.width),
    scale: +(box.width / viewBox[2]).toFixed(2),
    texts: texts.length,
    gutter: gutterLabels.length,
    inline: svg.querySelectorAll('text.lane-inline').length,
    ticks: svg.querySelectorAll('text.scene-label').length,
    gutterMismatches,
    overlaps,
    outside,
  }
}

let server
let browser
const report = {
  fixtures: ['denseStorylineData(40, 12)', 'fixtureStorylineData() (Bell Book)'],
  cases: [],
  ok: false,
}
try {
  writeHarness()
  server = await createServer({
    root: webRoot,
    configFile: false,
    logLevel: 'silent',
    plugins: [svelte()],
    resolve: { conditions: ['browser'] },
    server: { port, strictPort: true },
  })
  await server.listen()
  const url = server.resolvedUrls?.local?.[0] ?? `http://localhost:${port}/`
  browser = await chromium.launch()
  for (const testCase of CASES) {
    const context = await browser.newContext({ viewport: { width: testCase.width, height: 1200 } })
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', (error) => errors.push(error.message))
    await page.goto(
      `${url}audit-harness/index.html?cast=40&scenes=12&fixture=${testCase.fixture ?? 'dense'}`,
      { waitUntil: 'networkidle' },
    )
    await page.locator('.storyline .chart-wrap svg').waitFor()
    if (testCase.expand) {
      const toggle = page.getByRole('button', { name: /Show \d+ more character/ })
      if (await toggle.count()) await toggle.click()
    }
    await page.waitForTimeout(100)
    const measured = await page.evaluate(measureInPage)
    const ok =
      measured.scrollWidth === measured.viewport &&
      (!measured.band || measured.band.scrollWidth <= measured.band.clientWidth + 1) &&
      measured.gutterMismatches.length === 0 &&
      measured.overlaps.length === 0 &&
      measured.outside.length === 0 &&
      errors.length === 0
    report.cases.push({ ...testCase, ok, errors, ...measured })
    await context.close()
  }
  report.ok = report.cases.every((testCase) => testCase.ok)
} finally {
  await browser?.close()
  await server?.close()
  rmSync(harnessDir, { recursive: true, force: true })
}

const output = JSON.stringify(report, null, 2)
if (jsonPath) writeFileSync(resolve(jsonPath), output + '\n')
console.log(output)
process.exitCode = report.ok ? 0 : 1
