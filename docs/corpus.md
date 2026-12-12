# Offline corpus

Run `go test ./corpus -count=1` from the repository root. No download, provider or API key is required. Use `corpus.Load(os.DirFS("."))` from that root to obtain model input by ID. Keep the [manifest](../corpus/manifest.json) and the answer key out of prompts.

The checked-in manifest is the list of approved editions. Review provenance, rights, permitted use, chapter boundaries and hashes before setting `verified` to true. Leave unreviewed text outside the repository. Package only entries returned by Load. It skips unverified entries and returns no books on a checksum failure. A new hash requires an edition review, even if the URL stayed the same.

All coordinates refer to the UTF-8 bytes of the local LF text. Chapter and part starts include the heading. Chapter ordinals begin at 1 and continue across parts. The manifest records the heading positions independently so that a part preamble can precede its first chapter.

## The Bell Book

[Original story](../testdata/stories/the-bell-book.txt) · [Evidence annotations](../testdata/stories/the-bell-book.json)

The four chapters test an alias, two identical warnings, a character mentioned while away, a flashback, a discrepancy in the passenger count and a final identity reveal. Each annotation gives an exact quote, its half-open byte interval [start, end), its chapter and the earliest chapter that supports the expectation. The warning first occurs in chapter 1 and becomes ambiguous in chapter 3. Keep the answer key separate even when testing a whole-work question.

## A Study in Scarlet

[Local text](../testdata/stories/a-study-in-scarlet.txt) · [Source edition #244](https://www.gutenberg.org/ebooks/244) · [Source licence](https://www.gutenberg.org/policy/license.html) · [Reuse guidance](https://www.gutenberg.org/policy/permission.html)

Arthur Conan Doyle’s novel is listed as public domain in the United States. Check local rights elsewhere. The manifest retains the source credit, edition date, licence reference and original download checksum. The distributed story contains the two parts and fourteen chapters, with the contents list and publisher notices excluded.

To reproduce the local text, verify the raw download against `source_sha256` before decoding it as UTF-8. Convert CRLF to LF, begin at the first unindented line equal to `PART I.`, and stop before the line beginning with `*** END OF THE PROJECT`. Trim trailing whitespace and append one LF. Compare the resulting bytes with `sha256`. Never refresh the pinned fixture automatically.
