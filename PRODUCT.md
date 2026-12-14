# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

The end goal is a reader of long novels and series: starting one, coming back after time away and needing to remember who is who, or exploring a book they already know.

Secondary audience: judges of the SubQ Savant competition, who need to see quickly what Savant does here and why its 4M-token context matters.

## Product Purpose

A reader's atlas for long stories. Open a novel, ask a question immediately, then follow a character or unresolved thread from the whole work down to the passage that matters. It should also be a comfortable e-reader in its own right, including on phones.

## Positioning

SubQ Savant reads the whole permitted text in one call, up to its 4M-token context, rather than answering from extracted fragments. Quotes are checked against the source before they link to a passage. Savant is front and centre on the landing page, with a section on how it is used, and in the reader beside its answers.

## Operating Context

- Readers open a public library edition, upload text or EPUB, paste text, or use a Book ID.
- Opening a book asks one question about what brings the reader here, remembered per book.
- Reading happens on desktop and phone, often in long sessions.

## Capabilities and Constraints

- Asking works before the background atlas is ready.
- Only exactly verified quotes link to the original passage.
- Spoilers are the reader's choice, not a fixed rule. One limit governs the whole reader (Ask, atlas, recap, source text) and can be changed from Ask.
- The only exception is an atlas peek: after a warning the atlas may show the whole book while everything else keeps the limit. Nothing from the full atlas appears before the reader confirms.
- Do not promise "spoiler-free": the model may already know famous books.
- A limited atlas or recap may need separate preparation; say so while it is not ready.
- Library source files are hard-wrapped plain text. Reflow is display-only; stored source bytes stay unchanged because quote positions depend on them.
- The book typeface is Literata (confirmed by the owner).

## Brand Commitments

Name: Sagabreaker. Model credit: SubQ Savant. Built on Keel and Chaaya.

## Evidence on Hand

- Public-domain library editions: `corpus/manifest.json`.
- Measurements, with fixture and live results kept separate: `docs/evaluation.md`.
- Demo script and recording status: `docs/demo.md`.
- No testimonials or press. Do not invent any.

## Product Principles

1. The book comes first; the atlas and Savant support the reading.
2. The reader decides what they are ready to know.
3. Show the evidence, and say plainly when there is not enough.
4. Never make the reader wait for analysis before they can read or ask.

## Accessibility & Inclusion

Target: WCAG 2.2 AA. Start with a report; the owner chooses which fixes to make.
