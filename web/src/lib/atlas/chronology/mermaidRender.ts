/**
 * Rendered Mermaid preview support (T9.2): the minimal structural
 * surface of the `mermaid` package this panel uses, plus the
 * defense-in-depth SVG sanitiser applied to everything it returns.
 *
 * The exporter (`mermaid.ts`, mirrored by the Go package) already
 * entity-escapes every label, and Mermaid itself runs with
 * `securityLevel: 'strict'` (labels are text, never HTML, and no
 * user-supplied interaction directives are honoured). Sanitising
 * the returned SVG is a second, independent barrier in case either
 * assumption ever breaks: the parsed tree must be an `<svg>` with
 * no script/foreign-object/active elements left, no event-handler
 * attributes, and no href/src that is not a same-document `#…`
 * reference (Mermaid's own marker refs are `#…`; everything our
 * exporter emits needs no external link). Anything uncertain —
 * unparseable, not SVG, no DOMParser — yields `null`, and the
 * caller falls back to the code-only preview.
 */

export interface MermaidModuleLike {
  initialize: (config: {
    startOnLoad: false
    securityLevel: 'strict'
    theme: 'default' | 'dark'
    htmlLabels: false
    flowchart: { htmlLabels: false; wrap: false }
  }) => void
  render: (id: string, text: string) => Promise<{ svg: string; bindFunctions?: unknown }>
}

export type MermaidLoader = () => Promise<MermaidModuleLike>

/**
 * Render-input entity handling (T9.2 remediation), chosen by
 * empirical tests against the real Mermaid renderer:
 *
 * - Feeding the exporter's entity-escaped text (`#quot;`, `#91;`,
 *   …) straight to Mermaid garbles the diagram: strict +
 *   htmlLabels:false text rendering double-escapes them, so labels
 *   literally display `&quot;&#91;…`.
 * - Decoding to literal characters and escaping the quote as `\"`
 *   is a Mermaid *parse error* (the flowchart grammar has no
 *   backslash escape inside quoted labels), as is a raw `"`.
 * - Decoding exporter entities back to literal characters inside
 *   each quoted label, then re-escaping only `&`→`&amp;`,
 *   `<`→`&lt;`, `>`→`&gt;` (which Mermaid's text path decodes
 *   correctly) and `"`→`&#34;`, renders brackets, quotes, `#`,
 *   `%`, `;`, `|`, braces, backslash and backtick faithfully
 *   (asserted against real Mermaid in mermaidRender.test.ts,
 *   including one-token labels containing every special char).
 *   The quote comes back from Mermaid mangled as `&&#34;`;
 *   `decodeMermaidRenderedSvg` reverses exactly that pattern in
 *   the returned SVG source (apply before sanitising). `&quot;`
 *   cannot be used for the quote instead: Mermaid garbles it the
 *   same double-escape way as the exporter entities.
 *
 * Only the text *inside* quoted label spans is transformed;
 * structural text (aliases, arrows, `["…"]` delimiters) is
 * untouched, and the code preview always shows the original
 * exporter text. Known limitation: labels that themselves contain
 * entity-looking literal text (e.g. the six characters `&quot;`)
 * or Mermaid directive syntax are subject to Mermaid's own label
 * sanitiser and may display imperfectly — the code preview below
 * remains authoritative, and single-token punctuation labels
 * (the realistic character-name case) render exactly.
 */
const EXPORTER_ENTITIES: ReadonlyArray<readonly [string, string]> = [
  ['#quot;', '"'],
  ['#92;', '\\'],
  ['#35;', '#'],
  ['#37;', '%'],
  ['#96;', '`'],
  ['#91;', '['],
  ['#93;', ']'],
  ['#123;', '{'],
  ['#125;', '}'],
  ['#124;', '|'],
  ['#59;', ';'],
  ['#60;', '<'],
  ['#62;', '>'],
  ['#38;', '&'],
]

/** Transform one exporter-escaped label span for Mermaid rendering. */
export function mermaidRenderLabel(exporterLabel: string): string {
  let out = ''
  let i = 0
  while (i < exporterLabel.length) {
    let ch: string | null = null
    for (const [entity, decoded] of EXPORTER_ENTITIES) {
      if (exporterLabel.startsWith(entity, i)) {
        ch = decoded
        i += entity.length
        break
      }
    }
    if (ch === null) {
      ch = exporterLabel[i]
      i++
    }
    out += ch === '"' ? '&#34;' : ch === '&' ? '&amp;' : ch === '<' ? '&lt;' : ch === '>' ? '&gt;' : ch
  }
  return out
}

/**
 * Transform a whole exporter text for Mermaid rendering: only the
 * contents of quoted label spans change (exporter labels never
 * contain a literal `"`, so spans are unambiguous).
 */
export function mermaidRenderText(exporterText: string): string {
  return exporterText.replace(
    /"([^"\n]*)"/g,
    (_whole, inner: string) => `"${mermaidRenderLabel(inner)}"`,
  )
}

/**
 * Reverse Mermaid's mangling of the `&#34;` quote placeholder in
 * rendered SVG source (`&&#34;` → `&quot;`, which the sanitiser's
 * XML parse then decodes to a literal `"` in the text node).
 */
export function decodeMermaidRenderedSvg(svg: string): string {
  return svg.replaceAll('&amp;&amp;#34;', '&quot;')
}

/** Elements that can execute, load or animate something: never kept. */
const BANNED_TAGS = new Set([
  'script',
  'handler',
  'foreignobject',
  'iframe',
  'object',
  'embed',
  'form',
  'base',
  'link',
  'meta',
  'audio',
  'video',
  'source',
  'track',
  'animate',
  'animatemotion',
  'animatetransform',
  'set',
])

/** CSS that can reach script or the network from a style block/attr. */
const DANGEROUS_CSS = /javascript\s*:|vbscript\s*:|expression\s*\(|-moz-binding|@import/i

/**
 * One CSS `url(…)` reference (quoted or bare). Only same-document
 * fragment targets (`url(#marker)`, which Mermaid legitimately
 * emits) survive; every other target is replaced by `none` in
 * style text/attributes, and kills a presentation attribute
 * (marker-end, fill, stroke, …) outright.
 */
function stripNonFragmentCssUrls(css: string): string {
  return css.replace(/url\(\s*(?:"([^"]*)"|'([^']*)'|([^)]*))\)/gi, (whole, dq, sq, bare) => {
    const target = (dq ?? sq ?? bare ?? '').trim()
    return target.startsWith('#') ? whole : 'none'
  })
}

function hasNonFragmentCssUrl(value: string): boolean {
  const re = /url\(\s*(?:"([^"]*)"|'([^']*)'|([^)]*))\)/gi
  let match: RegExpExecArray | null
  while ((match = re.exec(value)) !== null) {
    const target = (match[1] ?? match[2] ?? match[3] ?? '').trim()
    if (!target.startsWith('#')) return true
  }
  return false
}

function localNameOf(node: Element): string {
  return (node.localName || node.tagName || '').toLowerCase()
}

function isDangerousUrl(value: string): boolean {
  const trimmed = value.replace(/[\s\u0000-\u0020]+/g, '').toLowerCase()
  return (
    trimmed.startsWith('javascript:') ||
    trimmed.startsWith('vbscript:') ||
    trimmed.startsWith('data:text/html')
  )
}

/**
 * Sanitise one rendered SVG string for insertion via `{@html}`.
 * Returns the reserialised SVG, or null when the input cannot be
 * trusted (parse failure, non-SVG root, no parser available).
 */
export function sanitizeMermaidSvg(svg: string): string | null {
  if (!svg || typeof DOMParser === 'undefined' || typeof XMLSerializer === 'undefined') {
    return null
  }
  let doc: Document
  try {
    doc = new DOMParser().parseFromString(svg, 'image/svg+xml')
  } catch {
    return null
  }
  const root = doc.documentElement
  if (!root || localNameOf(root) !== 'svg') return null
  if (root.getElementsByTagName('parsererror').length > 0) return null

  // Walk a snapshot (root included: its own on* attributes count
  // too): removals mutate the tree while we traverse.
  const elements = [root, ...Array.from(root.getElementsByTagName('*'))]
  for (const el of elements) {
    const tag = localNameOf(el)
    if (BANNED_TAGS.has(tag)) {
      el.remove()
      continue
    }
    if (tag === 'style') {
      const cleaned = stripNonFragmentCssUrls(el.textContent ?? '')
      if (DANGEROUS_CSS.test(cleaned)) {
        el.remove()
        continue
      }
      if (cleaned !== (el.textContent ?? '')) {
        el.textContent = cleaned
      }
      // Fall through: a retained <style> element's OWN attributes
      // (on*, href, …) get the same sanitisation as every other
      // element below.
    }
    // <a> wrappers survive (their shapes carry the labels), but no
    // attribute may carry an event handler or a non-fragment URL.
    for (const attr of Array.from(el.attributes)) {
      const name = attr.name.toLowerCase()
      const value = attr.value
      if (name.startsWith('on') || isDangerousUrl(value)) {
        el.removeAttribute(attr.name)
        continue
      }
      if (
        (name === 'href' || name === 'xlink:href' || name === 'src' || name === 'action' ||
          name === 'formaction' || name === 'data' || name === 'poster' || name === 'cite') &&
        !value.trim().startsWith('#')
      ) {
        el.removeAttribute(attr.name)
        continue
      }
      if (name === 'style') {
        const cleaned = stripNonFragmentCssUrls(value)
        if (DANGEROUS_CSS.test(cleaned)) {
          el.removeAttribute(attr.name)
        } else if (cleaned !== value) {
          el.setAttribute(attr.name, cleaned)
        }
        continue
      }
      // marker-end/start/mid, fill, stroke and friends may carry
      // url(…) references: only fragment targets survive.
      if (hasNonFragmentCssUrl(value)) {
        el.removeAttribute(attr.name)
      }
    }
  }

  let serialized: string
  try {
    serialized = new XMLSerializer().serializeToString(root)
  } catch {
    return null
  }
  if (
    !serialized ||
    /<script[\s>]/i.test(serialized) ||
    /<foreignobject[\s>]/i.test(serialized) ||
    /<handler[\s>]/i.test(serialized)
  ) {
    return null
  }
  return serialized
}

/**
 * App theme → Mermaid theme. Chaaya stores the resolved palette in
 * the `data-theme` attribute on `<html>` (`:root[data-theme='dark']`
 * in style.css); anything other than exactly 'dark' is the light
 * 'default' Mermaid theme. This is a pure reader: the component
 * tracks the attribute reactively (MutationObserver → state) and
 * passes the current theme into each render, so a theme toggle
 * re-renders the preview in the new theme.
 */
export function mermaidTheme(doc: Document | undefined = typeof document !== 'undefined' ? document : undefined): 'default' | 'dark' {
  return doc?.documentElement?.getAttribute('data-theme') === 'dark' ? 'dark' : 'default'
}

/** Stable short hash of the export text (+theme) for render ids/keys. */
export function mermaidPreviewKey(text: string, theme: string): string {
  let hash = 0x811c9dc5
  const input = `${theme}\n${text}`
  for (let i = 0; i < input.length; i++) {
    hash ^= input.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193)
  }
  return `mermaid-preview-${(hash >>> 0).toString(16).padStart(8, '0')}`
}

/**
 * Give a rendered diagram its natural width. Mermaid sizes the SVG to
 * 100% of its container, so a wide graph is shrunk until its labels
 * are unreadable; at the viewBox width the text stays at its drawn
 * size and the preview scrolls instead. Returns the input unchanged
 * when the root has no usable viewBox.
 */
export function mermaidAtNaturalSize(svg: string): string {
  const open = svg.match(/^\s*<svg\b[^>]*>/)
  if (!open) return svg
  const box = open[0].match(/\bviewBox="\s*[-\d.]+[\s,]+[-\d.]+[\s,]+([\d.]+)[\s,]+([\d.]+)\s*"/)
  if (!box) return svg
  const width = Math.round(Number(box[1]))
  if (!Number.isFinite(width) || width <= 0) return svg
  let tag = open[0].replace(/\s(width|height)="[^"]*"/g, '')
  tag = tag.replace(/^(\s*<svg\b)/, `$1 width="${width}"`)
  return svg.replace(open[0], tag)
}
