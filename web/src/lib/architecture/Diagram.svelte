<script lang="ts">
  import type { Snippet } from 'svelte'

  // One drawn diagram: an inline SVG plus its visible caption. The drawing
  // is drawn in a 360-unit-wide viewBox on purpose: at 390px the figure is
  // about 360 CSS px wide, so one unit is about one pixel and the labels
  // keep their size instead of shrinking with the drawing. The styles for
  // everything inside the drawing live with the page that shows it
  // (Architecture.svelte), so a diagram is only meaningful there.
  let {
    id,
    title,
    description,
    caption,
    height,
    children,
  }: {
    /** Prefix for this figure's title and description ids; unique per page. */
    id: string
    /** Short name of the drawing, shown in the caption and read as the image name. */
    title: string
    /** Plain-text account of the drawing, read by assistive technology. */
    description: string
    /** Visible sentence under the drawing. */
    caption: string
    /** viewBox height in units; the width is always 360. */
    height: number
    children: Snippet
  } = $props()
</script>

<figure class="diagram">
  <svg
    viewBox={`0 0 360 ${height}`}
    role="img"
    aria-labelledby={`${id}-title ${id}-desc`}
    preserveAspectRatio="xMidYMin meet"
  >
    <title id={`${id}-title`}>{title}</title>
    <desc id={`${id}-desc`}>{description}</desc>
    {@render children()}
  </svg>
  <figcaption><strong>{title}.</strong> {caption}</figcaption>
</figure>
