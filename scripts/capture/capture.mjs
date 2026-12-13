#!/usr/bin/env node
/**
 * Deterministic constellation capture (T7.4) — owner-run, not CI.
 *
 * Opens the built reader with `?constellation=<seed>&fixture=1`,
 * steps the seeded camera keyframes at fixed timestamps via
 * `window.__constellationSeek`, screenshots each frame, and encodes
 * the PNG sequence to MP4 with ffmpeg. Same seed + same fixture
 * scope → repeatable frames. This supplements docs/demo.md; it does
 * not replace the manual demo recording.
 *
 * Setup (once):
 *   cd web && npm install
 *   npx playwright install chromium        # or pass --browser <path>
 *   npm run build && npx vite preview --port 4173   # in another shell
 *
 * Run:
 *   node scripts/capture/capture.mjs [--url http://localhost:4173/]
 *     [--seed 42] [--fps 12] [--seconds 8] [--out scripts/capture/out]
 *     [--browser /path/to/chrome] [--reduced]
 *
 * `playwright` is a web/ devDependency; this script resolves it via
 * createRequire anchored at web/package.json, so it runs from the
 * repo root without a second package.json. Requires ffmpeg on PATH.
 * Output frames + mp4 land in --out (gitignored). If WebGL is
 * unavailable in the capture browser the component's static fallback
 * is recorded instead and the mode is printed — frames stay
 * reproducible either way.
 */
import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readdirSync, rmSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const webRoot = resolve(here, '../../web')

function parseArgs(argv) {
  const args = {
    url: 'http://localhost:4173/',
    seed: '42',
    fps: 12,
    seconds: 8,
    out: join(here, 'out'),
    browser: '',
    reduced: false,
  }
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    const next = () => {
      const value = argv[++i]
      if (value === undefined) throw new Error(`Missing value for ${arg}`)
      return value
    }
    switch (arg) {
      case '--url': args.url = next(); break
      case '--seed': args.seed = next(); break
      case '--fps': args.fps = Number(next()); break
      case '--seconds': args.seconds = Number(next()); break
      case '--out': args.out = resolve(next()); break
      case '--browser': args.browser = next(); break
      case '--reduced': args.reduced = true; break
      case '--help': case '-h':
        console.log('node scripts/capture/capture.mjs [--url URL] [--seed N] [--fps N] [--seconds N] [--out DIR] [--browser PATH] [--reduced]')
        process.exit(0)
        break
      default:
        throw new Error(`Unknown argument: ${arg} (see --help)`)
    }
  }
  if (!Number.isFinite(args.fps) || args.fps <= 0) throw new Error('--fps must be a positive number')
  if (!Number.isFinite(args.seconds) || args.seconds <= 0) throw new Error('--seconds must be a positive number')
  args.seed = String(args.seed).trim()
  if (!args.seed) {
    throw new Error('--seed must be non-empty (usage: capture.mjs [--seed 42] [--url URL] [--fps N] [--seconds N] [--out DIR] [--browser PATH] [--reduced])')
  }
  return args
}

function loadPlaywright() {
  try {
    const requireFromWeb = createRequire(join(webRoot, 'package.json'))
    return requireFromWeb('playwright')
  } catch {
    throw new Error(
      'playwright is not installed. Run: cd web && npm install && npx playwright install chromium',
    )
  }
}

function candidateBrowsers(explicit) {
  const home = process.env.HOME ?? ''
  const cached = []
  const cacheDir = join(home, '.cache/ms-playwright')
  try {
    for (const entry of readdirSync(cacheDir).sort().reverse()) {
      if (entry.startsWith('chromium_headless_shell-')) {
        cached.push(
          join(cacheDir, entry, 'chrome-linux/headless_shell'),
          join(cacheDir, entry, 'chrome-headless-shell-linux64/chrome-headless-shell'),
        )
      } else if (entry.startsWith('chromium-')) {
        cached.push(
          join(cacheDir, entry, 'chrome-linux/chrome'),
          join(cacheDir, entry, 'chrome-linux64/chrome'),
        )
      }
    }
  } catch {
    // No playwright browser cache; fall through to system browsers.
  }
  const candidates = [
    explicit,
    process.env.SAGABREAKER_CHROMIUM,
    ...cached,
    '/usr/bin/google-chrome-stable',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
  ].filter(Boolean)
  return [...new Set(candidates)].filter((p) => existsSync(p))
}

async function launchBrowser(playwright, explicitPath) {
  const attempts = []
  const tried = new Set()
  const tryLaunch = async (options, label) => {
    const key = JSON.stringify(options)
    if (tried.has(key)) return null
    tried.add(key)
    try {
      return await playwright.chromium.launch({ headless: true, ...options })
    } catch (error) {
      attempts.push(`${label}: ${error instanceof Error ? error.message.split('\n')[0] : String(error)}`)
      return null
    }
  }
  const browser = await tryLaunch({}, 'playwright-managed chromium')
  if (browser) return browser
  for (const executablePath of candidateBrowsers(explicitPath)) {
    const found = await tryLaunch({ executablePath }, executablePath)
    if (found) return found
  }
  throw new Error(
    'No Chromium browser available for capture. Install one with ' +
      '`cd web && npx playwright install chromium`, or pass --browser <path>. Attempts:\n  ' +
      attempts.join('\n  '),
  )
}

function requireFfmpeg() {
  const probe = spawnSync('ffmpeg', ['-version'], { encoding: 'utf8' })
  if (probe.error || probe.status !== 0) {
    throw new Error('ffmpeg not found on PATH. Install ffmpeg (e.g. apt install ffmpeg) and retry.')
  }
}

async function main() {
  const args = parseArgs(process.argv.slice(2))
  requireFfmpeg()
  const playwright = loadPlaywright()

  const url = new URL(args.url)
  url.searchParams.set('constellation', args.seed)
  url.searchParams.set('fixture', '1')

  const frameCount = Math.max(1, Math.round(args.fps * args.seconds))
  mkdirSync(args.out, { recursive: true })
  const framesDir = join(args.out, 'frames')
  rmSync(framesDir, { recursive: true, force: true })
  mkdirSync(framesDir, { recursive: true })

  const browser = await launchBrowser(playwright, args.browser)
  try {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 800 },
      deviceScaleFactor: 1,
      // Playwright >= 1.66: BrowserContext has no emulateMedia();
      // reducedMotion is a newContext option.
      ...(args.reduced ? { reducedMotion: 'reduce' } : {}),
    })
    const page = await context.newPage()
    page.on('pageerror', (error) => console.error('page error:', error.message))
    await page.goto(url.toString(), { waitUntil: 'networkidle' })
    await page.waitForFunction(
      () => window.__constellationReady === true,
      undefined,
      { timeout: 30000 },
    )
    await page.locator('[data-testid="constellation-panel"]').scrollIntoViewIfNeeded()
    const mode = await page.evaluate(() => window.__constellationMode)
    const graph = await page.evaluate(() => window.__constellationGraph)
    console.error(
      `capture mode=${mode ?? 'unknown'} seed=${args.seed} nodes=${graph?.nodes?.length ?? '?'} edges=${graph?.edges ?? '?'}`,
    )

    for (let frame = 0; frame < frameCount; frame++) {
      const t = frame / args.fps
      await page.evaluate((time) => window.__constellationSeek?.(time), t)
      await page.waitForFunction(
        (time) => Math.abs((window.__constellationFrameTime ?? -1) - time) < 1e-6,
        t,
        { timeout: 10000 },
      )
      const name = `frame-${String(frame).padStart(4, '0')}.png`
      await page.screenshot({ path: join(framesDir, name) })
    }
    await context.close()
  } finally {
    await browser.close()
  }

  const mp4 = join(args.out, 'constellation.mp4')
  const ffmpeg = spawnSync(
    'ffmpeg',
    [
      '-y', '-framerate', String(args.fps),
      '-i', join(framesDir, 'frame-%04d.png'),
      '-c:v', 'libx264', '-pix_fmt', 'yuv420p',
      mp4,
    ],
    { encoding: 'utf8' },
  )
  if (ffmpeg.status !== 0) {
    throw new Error(`ffmpeg failed:\n${ffmpeg.stderr ?? ''}`)
  }
  console.log(`wrote ${frameCount} frames to ${framesDir}`)
  console.log(`wrote ${mp4} (seed=${args.seed}, fps=${args.fps}, seconds=${args.seconds})`)
}

main().catch((error) => {
  console.error(`capture failed: ${error instanceof Error ? error.message : String(error)}`)
  process.exit(1)
})
