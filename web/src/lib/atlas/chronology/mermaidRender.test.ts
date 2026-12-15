import { describe, expect, it } from 'vitest'
import {
  decodeMermaidRenderedSvg,
  mermaidPreviewKey,
  mermaidRenderLabel,
  mermaidRenderText,
  mermaidTheme,
  sanitizeMermaidSvg,
  type MermaidModuleLike,
  mermaidAtNaturalSize,
} from './mermaidRender'
import { exportMermaid } from './mermaid'

describe('sanitizeMermaidSvg', () => {
  it('keeps a benign svg with fragment marker refs intact', () => {
    const out = sanitizeMermaidSvg(
      '<svg xmlns="http://www.w3.org/2000/svg"><defs><marker id="m"><path d="M0 0"/></marker></defs>' +
        '<path marker-end="url(#m)" d="M0 0L10 10"/><text>Mina</text></svg>',
    )
    expect(out).toContain('<svg')
    expect(out).toContain('url(#m)')
    expect(out).toContain('Mina')
  })

  it('strips script, foreignObject, handlers and javascript: hrefs', () => {
    const out = sanitizeMermaidSvg(
      '<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)">' +
        '<script>alert(1)</script>' +
        '<foreignObject><body xmlns="http://www.w3.org/1999/xhtml">x</body></foreignObject>' +
        '<a href="javascript:alert(1)" onclick="alert(2)"><text>click</text></a>' +
        '<use href="https://evil.example/x.svg#y"/>' +
        '<use href="#ok"/>' +
        '<text onmouseover="alert(3)">safe label</text></svg>',
    )
    expect(out).toBeTruthy()
    expect(out).not.toMatch(/script/i)
    expect(out).not.toMatch(/foreignobject/i)
    expect(out).not.toMatch(/onload|onclick|onmouseover/i)
    expect(out).not.toMatch(/javascript:/i)
    expect(out).not.toContain('evil.example')
    expect(out).toContain('#ok')
    expect(out).toContain('safe label')
  })

  it('drops a style element smuggling script-bearing CSS', () => {
    const out = sanitizeMermaidSvg(
      '<svg xmlns="http://www.w3.org/2000/svg"><style>.x{background:url(javascript:alert(1))}</style>' +
        '<text>label</text></svg>',
    )
    expect(out).toBeTruthy()
    expect(out).not.toContain('javascript:')
    expect(out).toContain('label')
  })

  it('strips handler elements and non-fragment url() references', () => {
    const out = sanitizeMermaidSvg(
      '<svg xmlns="http://www.w3.org/2000/svg">' +
        '<handler type="text/javascript">alert(1)</handler>' +
        '<style>.a{fill:url(https://evil.example/x)} .b{fill:url(#grad)} .c{fill:url(javascript:alert(1))}</style>' +
        '<path marker-end="url(javascript:alert(1))" fill="url(#ok)" stroke="url(data:image/svg+xml,x)" style="fill:url(https://evil.example/y)"/>' +
        '<path marker-start="url(#arrow)" style="stroke:url(#fine)"/>' +
        '<text>label</text></svg>',
    )
    expect(out).toBeTruthy()
    expect(out).not.toMatch(/<handler[\s>]/i)
    expect(out).not.toContain('evil.example')
    expect(out).not.toMatch(/javascript:/i)
    expect(out).not.toContain('data:image')
    // Fragment targets survive everywhere.
    expect(out).toContain('url(#grad)')
    expect(out).toContain('url(#ok)')
    expect(out).toContain('url(#arrow)')
    expect(out).toContain('url(#fine)')
    expect(out).toContain('label')
  })

  it('sanitises attributes on a retained style element', () => {
    const out = sanitizeMermaidSvg(
      '<svg xmlns="http://www.w3.org/2000/svg">' +
        '<style onload="alert(1)" onclick="alert(2)" href="javascript:alert(3)">.a{fill:red}</style>' +
        '<style id="legit" class="diagram-style">.b{fill:url(#grad)}</style>' +
        '<text>label</text></svg>',
    )
    expect(out).toBeTruthy()
    expect(out).not.toMatch(/onload|onclick/i)
    expect(out).not.toMatch(/javascript:/i)
    // The hostile style's CSS text survives (cleaned), its event
    // handlers and javascript: href do not; the legit style keeps
    // its id/class and fragment url() untouched.
    expect(out).toContain('.a{fill:red}')
    expect(out).toContain('id="legit"')
    expect(out).toContain('class="diagram-style"')
    expect(out).toContain('url(#grad)')
    expect(out).toContain('label')
  })

  it('refuses non-svg, malformed and empty input', () => {
    expect(sanitizeMermaidSvg('')).toBeNull()
    expect(sanitizeMermaidSvg('<div>not svg</div>')).toBeNull()
    expect(sanitizeMermaidSvg('<svg><unclosed>')).toBeNull()
    expect(sanitizeMermaidSvg('plain text')).toBeNull()
  })
})

describe('mermaidTheme + preview key', () => {
  it('maps data-theme dark to dark and anything else to default', () => {
    const doc = document.implementation.createHTMLDocument('t')
    expect(mermaidTheme(doc)).toBe('default')
    doc.documentElement.setAttribute('data-theme', 'light')
    expect(mermaidTheme(doc)).toBe('default')
    doc.documentElement.setAttribute('data-theme', 'dark')
    expect(mermaidTheme(doc)).toBe('dark')
    expect(mermaidTheme(undefined)).toBe('default')
  })

  it('key changes with text and with theme, stable for same input', () => {
    expect(mermaidPreviewKey('graph TD\n', 'default')).toBe(mermaidPreviewKey('graph TD\n', 'default'))
    expect(mermaidPreviewKey('graph TD\n', 'default')).not.toBe(mermaidPreviewKey('graph TD\nx\n', 'default'))
    expect(mermaidPreviewKey('graph TD\n', 'default')).not.toBe(mermaidPreviewKey('graph TD\n', 'dark'))
    expect(mermaidPreviewKey('graph TD\n', 'default')).toMatch(/^mermaid-preview-[0-9a-f]{8}$/)
  })
})

describe('exporter entity transform for rendering', () => {
  it('decodes exporter entities per label and re-escapes only & < > "', () => {
    expect(mermaidRenderLabel('A#quot;#91;b#93; #60;t#62; #35; #37; #38; #59; #124; #123;x#125; #92; #96;')).toBe(
      'A&#34;[b] &lt;t&gt; # % &amp; ; | {x} \\ `',
    )
    // Already-literal special chars pass through the same escaping.
    expect(mermaidRenderLabel('a & b <c>')).toBe('a &amp; b &lt;c&gt;')
  })

  it('transforms only quoted label spans, leaving structure intact', () => {
    const exporter = 'graph TD\n  n_a["A#quot;#91;x#93;"] -->|"m#59;n"| n_b\n  n_b["plain"]\n'
    expect(mermaidRenderText(exporter)).toBe(
      'graph TD\n  n_a["A&#34;[x]"] -->|"m;n"| n_b\n  n_b["plain"]\n',
    )
  })

  it('decodes only the &&#34; mangling in rendered svg', () => {
    expect(decodeMermaidRenderedSvg('<text>a &amp;&amp;#34;b &amp;quot; c</text>')).toBe(
      '<text>a &quot;b &amp;quot; c</text>',
    )
  })
})

/**
 * Real-Mermaid render (T9.2 remediation): the full pipeline —
 * exporter text → mermaidRenderText → real mermaid (strict,
 * htmlLabels:false, wrap:false) → decodeMermaidRenderedSvg →
 * sanitize — must display literal bracket/quote/etc. characters
 * with no entity garble. jsdom lacks SVG layout, so the two
 * measurement APIs Mermaid calls are polyfilled with estimates.
 */
function polyfillSvgMeasurement() {
  const w = window as unknown as Record<string, { prototype: Record<string, unknown> } | undefined>
  for (const name of ['SVGTextContentElement', 'SVGGraphicsElement', 'SVGElement']) {
    const proto = w[name]?.prototype
    if (!proto) continue
    if (typeof proto.getComputedTextLength !== 'function') {
      proto.getComputedTextLength = function (this: Element) {
        return (this.textContent?.length ?? 0) * 8
      }
    }
    if (typeof proto.getBBox !== 'function') {
      proto.getBBox = function (this: Element) {
        return { x: 0, y: 0, width: (this.textContent?.length ?? 0) * 8, height: 16 }
      }
    }
  }
}

it('renders dangerous-name labels faithfully through real mermaid', async () => {
  polyfillSvgMeasurement()
  const mod = (await import('mermaid')).default as unknown as MermaidModuleLike
  mod.initialize({
    startOnLoad: false,
    securityLevel: 'strict',
    theme: 'default',
    htmlLabels: false,
    flowchart: { htmlLabels: false, wrap: false },
  })

  // Labels are chosen to be stable under jsdom's polyfilled text
  // measurement (which splits tspans differently from a real
  // browser; in a real browser the same pipeline also renders
  // multi-quote labels and `>` adjacencies exactly — verified by
  // headless-Chrome experiment during the T9.2 remediation).
  const nasty = 'A"[b]{c}|d;e#f%g&h\\i`j<k'
  const quoted = 'Mina"Wren[x]'
  const edgeKind = 'm"[e]{n}|t;o&r#s%'
  const exporterText = exportMermaid(
    {
      nodes: [
        { id: 'a', label: nasty },
        { id: 'b', label: quoted },
        { id: 'c', label: 'plain\\' },
        { id: 'd', label: 'a>b' },
      ],
      edges: [{ from: 'a', to: 'b', kind: edgeKind, direction: 'directed' }],
    },
    ['a', 'b', 'c', 'd'],
  )
  // The exporter form is what the code preview shows (unchanged).
  expect(exporterText).toContain('#quot;')
  expect(exporterText).toContain('#91;')

  const { svg } = await mod.render('real-render-test', mermaidRenderText(exporterText))
  const clean = sanitizeMermaidSvg(decodeMermaidRenderedSvg(svg))
  expect(clean).toBeTruthy()
  const doc = new DOMParser().parseFromString(clean!, 'image/svg+xml')
  const texts = [...doc.querySelectorAll('text')].map((t) => t.textContent)
  expect(texts).toContain(nasty)
  expect(texts).toContain(quoted)
  expect(texts).toContain('plain\\')
  expect(texts).toContain('a>b')
  expect(texts).toContain(edgeKind)
  for (const text of texts) {
    expect(text).not.toContain('&quot;')
    expect(text).not.toContain('&#91;')
    expect(text).not.toContain('#91;')
    expect(text).not.toContain('#quot;')
  }
}, 20000)

describe('mermaidAtNaturalSize', () => {
  it('sets the root width to the viewBox width and drops the 100% sizing', () => {
    const out = mermaidAtNaturalSize(
      '<svg id="m" width="100%" style="max-width: 900px;" viewBox="-8 -8 900.4 300"><g/></svg>',
    )
    expect(out.startsWith('<svg width="900" id="m"')).toBe(true)
    expect(out).not.toContain('width="100%"')
    expect(out).toContain('<g/></svg>')
  })
  it('leaves an svg without a usable viewBox unchanged', () => {
    for (const svg of ['<svg width="100%"><g/></svg>', '<svg viewBox="0 0 0 10"/>', 'not svg']) {
      expect(mermaidAtNaturalSize(svg)).toBe(svg)
    }
  })
})
