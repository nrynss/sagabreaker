#!/usr/bin/env node
/**
 * Records the demo film against the live reader. Owner-run, not CI.
 *
 *   node scripts/demo/record.mjs [--url URL] [--out DIR] [--browser PATH] [--still PNG]
 *
 * It asks real questions, so each run costs a few Savant calls. One browser
 * session is filmed. Captions sit in a bar under the app, never over it. Long
 * waits are sped up, and the caption says how long they really took. The only
 * thing added to the page is a visible mouse pointer. --still swaps the landing
 * page's demo still for the new one, which ships with the film.
 * Needs `npm ci` in web/, Chrome and ffmpeg. Writes demo.mp4, demo-poster.png
 * and timeline.json to --out.
 */
import { spawnSync } from 'node:child_process'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const { chromium } = createRequire(resolve(here, '../../web/package.json'))('playwright')
const arg = (name, fallback) => {
  const i = process.argv.indexOf('--' + name)
  return i < 0 ? fallback : process.argv[i + 1]
}
const url = arg('url', 'https://sagabreaker.nryn.dev/')
const out = resolve(arg('out', join(here, 'out')))
const W = 1920, APP = 982, BAR = 98, FPS = 30
rmSync(join(out, 'frames'), { recursive: true, force: true })
mkdirSync(join(out, 'frames'), { recursive: true })

const browser = await chromium.launch({ executablePath: arg('browser', '/usr/bin/google-chrome-stable') })
const context = await browser.newContext({
  viewport: { width: 1760, height: 900 }, deviceScaleFactor: W / 1760, colorScheme: 'light',
})
await context.addInitScript(() => {
  const place = (x, y, down) => {
    let el = document.getElementById('film-pointer')
    if (!el) {
      if (!document.body) return
      el = document.createElement('div')
      el.id = 'film-pointer'
      el.popover = 'manual'
      el.innerHTML = '<svg width="26" height="26" viewBox="0 0 24 24"><path d="M4 2l15 11-7 1-4 7z" fill="#111" stroke="#fff" stroke-width="1.6"/></svg>'
      el.style.cssText = 'position:fixed;margin:0;padding:0;border:0;background:none;overflow:visible;pointer-events:none;inset:auto'
      document.body.append(el)
    }
    // Dialogs open in the top layer; showing the popover again keeps it above.
    if (document.querySelector('dialog[open]') && el.matches(':popover-open')) el.hidePopover()
    if (!el.matches(':popover-open')) el.showPopover()
    el.style.left = x - 4 + 'px'
    el.style.top = y - 2 + 'px'
    el.style.transform = down ? 'scale(.8)' : ''
  }
  addEventListener('mousemove', (e) => place(e.clientX, e.clientY, false), true)
  addEventListener('mousedown', (e) => place(e.clientX, e.clientY, true), true)
  addEventListener('mouseup', (e) => place(e.clientX, e.clientY, false), true)
})
const page = await context.newPage()
const still = arg('still', '')
if (still) await page.route('**/posters/demo-poster.png', (route) => route.fulfill({ path: still }))
const problems = []
page.on('pageerror', (e) => problems.push('page error: ' + e.message))
page.on('response', (r) => {
  // A book with no recap yet answers 404 by design.
  if (r.status() >= 400 && !r.url().includes('/recap')) problems.push(r.status() + ' ' + r.url())
})

const frames = [], captions = [], waits = []
const now = () => Date.now() / 1000
const pause = (s) => page.waitForTimeout(s * 1000)
const say = (text) => captions.push({ t: now(), text })
let mouse = { x: 900, y: 500 }
async function point(locator) {
  await locator.scrollIntoViewIfNeeded()
  const b = await locator.boundingBox()
  const to = { x: b.x + Math.min(b.width / 2, 160), y: b.y + b.height / 2 }
  for (let i = 1; i <= 24; i++) {
    const k = i / 24, e = k * k * (3 - 2 * k)
    await page.mouse.move(mouse.x + (to.x - mouse.x) * e, mouse.y + (to.y - mouse.y) * e)
    await pause(0.018)
  }
  mouse = to
  await pause(0.25)
}
async function click(locator) {
  await point(locator)
  await page.mouse.down()
  await pause(0.09)
  await page.mouse.up()
}
async function wheel(total, steps = 30) {
  for (let i = 0; i < steps; i++) {
    await page.mouse.wheel(0, total / steps)
    await pause(0.03)
  }
}
const button = (name) => page.getByRole('button', { name }).first()
const history = page.locator('.history').first()

async function open(title, choice) {
  await click(page.getByRole('button', { name: 'Open ' + title }))
  await page.getByText('What brings you to this book?').waitFor({ timeout: 60000 })
  await pause(1.4)
  await click(button(choice))
}
async function ask(question, waiting, expect) {
  await click(page.getByLabel('Ask a question').last())
  await page.keyboard.type(question, { delay: 38 })
  await pause(0.5)
  await click(button('Send question'))
  await pause(1.2)
  const from = now()
  const caption = { t: from, text: waiting }
  captions.push(caption)
  await page.waitForFunction(() => ![...document.querySelectorAll('button')].some((b) => /^Stop/.test(b.textContent.trim())), null, { timeout: 180000 })
  const real = now() - from
  if (real > 6) {
    waits.push({ from, to: now(), play: 4.5 })
    caption.text = `${waiting} (${Math.round(real + 1.2)} s, sped up)`
  }
  const text = await history.innerText()
  if (!expect.test(text)) throw new Error('unexpected answer: ' + text.slice(-600))
  // Bring the last question and its answer back into view.
  await history.evaluate((el) => {
    const turns = [...el.querySelectorAll('*')].filter((n) => /^Savant read/.test(n.textContent.trim()) && !n.children.length)
    turns.at(-1)?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  })
}

let failed
const cdp = await context.newCDPSession(page)
cdp.on('Page.screencastFrame', ({ data, sessionId, metadata }) => {
  const file = `frames/${String(frames.length).padStart(5, '0')}.jpg`
  writeFileSync(join(out, file), Buffer.from(data, 'base64'))
  frames.push({ t: metadata.timestamp, file })
  cdp.send('Page.screencastFrameAck', { sessionId }).catch(() => {})
})
try {
  await page.goto(url, { waitUntil: 'networkidle' })
  await page.mouse.move(mouse.x, mouse.y)
  await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 92, maxWidth: W, maxHeight: 1080, everyNthFrame: 1 })
  say('Sagabreaker answers questions about whole books, and shows you the passage.')
  await pause(4)
  say('18 public books on the shelf. No sign-up needed.')
  await click(page.getByRole('link', { name: 'Browse the library' }))
  await pause(2.6)

  say('The King James Bible: 66 books, about 1.2 million tokens.')
  await open('The King James Version of the Bible', /Read it, or don/)
  await pause(2)
  await ask('What did the stone do to the image in Nebuchadnezzar’s dream?', 'Savant reads the entire Bible in one call', /Verified/)
  say('The answer is the book’s own words, checked against the source.')
  await pause(4)
  await click(page.getByRole('button', { name: /Verified/ }).first())
  say('Click the quote to land on the verse, in the Book of Daniel.')
  await pause(5)

  await click(page.getByRole('button', { name: 'Library', exact: true }))
  await pause(1)
  say('Halfway through a mystery? Say where you stopped.')
  await open('A Study in Scarlet', /Coming back to it/)
  await pause(0.8)
  await click(page.locator('.chapters .chapter').nth(2))
  await pause(0.6)
  await click(page.locator('.proceed'))
  await page.locator('dialog.opening[open]').waitFor({ state: 'detached', timeout: 30000 }).catch(() => {})
  await pause(2.5)
  await ask('Who murdered Enoch Drebber?', 'Savant is sent chapters 1 to 3, and nothing later', /enough evidence/)
  say('Chapter 3 hasn’t named the killer, so the answer doesn’t either.')
  await pause(4.5)
  say('Finished the book? Let Savant read all of it.')
  await point(page.locator('#ask-limit'))
  await page.locator('#ask-limit').selectOption('0')
  await pause(3)
  await ask('Who murdered Enoch Drebber?', 'The same question, with the whole book', /Jefferson Hope/)
  say('Now it answers, with the line that proves it.')
  await pause(3.5)
  await click(page.getByRole('button', { name: /Verified/ }).last())
  await pause(4.5)

  await click(page.getByRole('button', { name: 'Library', exact: true }))
  await pause(1)
  say('Every book also has a story atlas, built by Savant.')
  await open('The Count of Monte Cristo', /Read it, or don/)
  const moment = page.getByRole('button', { name: /Dantès takes the dead Faria/ })
  await moment.waitFor({ timeout: 60000 })
  await pause(2.2)
  await point(page.locator('#panel2 h1').first())
  say('49 key moments across 117 chapters, each tied to its passage.')
  await wheel(1500, 70)
  await pause(1.5)
  await wheel(-620, 30)
  await click(moment)
  await pause(1.2)
  await page.keyboard.press('Enter')
  say('Pick a moment and read it where it happens.')
  await pause(5)

  await click(page.getByRole('button', { name: 'Sagabreaker home' }))
  say('sagabreaker.nryn.dev · Built with SubQ Savant')
  await pause(4.5)
} catch (e) {
  failed = e
  await page.screenshot({ path: join(out, 'failed.png') })
}
const end = now()
await cdp.send('Page.stopScreencast').catch(() => {})
await browser.close()
writeFileSync(join(out, 'timeline.json'), JSON.stringify({ end, captions, waits, frames, problems }, null, 1))
if (problems.length) console.log('problems:', problems)
if (failed) throw failed

// Real time to film time: each long wait plays in a few seconds.
const t0 = captions[0].t
const film = (t) => t - t0 - waits.reduce((cut, w) => {
  if (t <= w.from) return cut
  const full = w.to - w.from
  return cut + Math.min(1, (t - w.from) / full) * (full - w.play)
}, 0)
const list = (items, file) => {
  const lines = ['ffconcat version 1.0']
  items.forEach((it, i) => {
    const until = i + 1 < items.length ? film(items[i + 1].t) : film(end)
    lines.push(`file '${it.file}'`, `duration ${Math.max(0.001, until - Math.max(0, film(it.t))).toFixed(4)}`)
  })
  lines.push(`file '${items.at(-1).file}'`)
  writeFileSync(join(out, file), lines.join('\n') + '\n')
}
const first = frames.findLastIndex((f) => f.t <= t0)
list(frames.slice(Math.max(0, first)), 'frames.ffconcat')

const painter = await chromium.launch({ executablePath: arg('browser', '/usr/bin/google-chrome-stable') })
const card = await painter.newPage({ viewport: { width: W, height: BAR } })
for (const [i, c] of captions.entries()) {
  c.file = `caption-${i}.png`
  await card.setContent(`<body style="margin:0;height:${BAR}px;display:grid;place-items:center;background:#24211d;color:#fffdf8;font:500 34px 'DM Sans',system-ui,sans-serif"><span></span>`)
  await card.locator('span').evaluate((el, text) => { el.textContent = text }, c.text)
  await card.screenshot({ path: join(out, c.file) })
}
await painter.close()
list(captions, 'captions.ffconcat')

const run = (...args) => {
  const r = spawnSync('ffmpeg', ['-v', 'error', '-y', ...args], { cwd: out, encoding: 'utf8' })
  if (r.status) throw new Error(r.stderr)
}
// Screenshots are full range; browsers expect video range.
const tv = 'out_range=tv:out_color_matrix=bt709'
run('-safe', '0', '-i', 'frames.ffconcat', '-safe', '0', '-i', 'captions.ffconcat', '-filter_complex',
  `[0:v]fps=${FPS},scale=${W}:${APP}:${tv},setsar=1,format=yuv420p[a];[1:v]fps=${FPS},scale=${W}:${BAR}:${tv},setsar=1,format=yuv420p[b];[a][b]vstack=shortest=1`,
  '-t', film(end).toFixed(2), '-c:v', 'libx264', '-preset', 'slow', '-crf', '23', '-color_range', 'tv', '-colorspace', 'bt709', '-color_primaries', 'bt709', '-color_trc', 'bt709', '-movflags', '+faststart', '-an', 'demo.mp4')
const verse = captions.find((c) => c.text.startsWith('Click the quote'))
run('-ss', (film(verse.t) + 4).toFixed(2), '-i', 'demo.mp4', '-vf', 'scale=1280:720:in_color_matrix=bt709,split[a][b];[a]palettegen[p];[b][p]paletteuse', '-frames:v', '1', 'demo-poster.png')
console.log('film', film(end).toFixed(1), 's')
for (const c of captions) console.log(film(c.t).toFixed(1).padStart(6), c.text)
