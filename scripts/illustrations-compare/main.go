// Command illustrations-compare is the offline BEFORE/AFTER harness for
// the illustrations prompt (T9.24). It renders the provider request body
// the stage would send with the previous prompt and with the current one,
// and compares cleaned drawings on disk. It never calls the provider: the
// request bodies are captured from a local transport, and the SVGs are
// files.
//
// Usage:
//
//	go run ./scripts/illustrations-compare
//	go run ./scripts/illustrations-compare -old-svg /tmp/sb-test-report/svg \
//	  -new-svg /tmp/sb-t924/svg -write-bodies /tmp/sb-t924/requests
//
// The old prompt comes from git (HEAD:prompts/illustrations.md) unless
// -old names a file. Pass -old once the new prompt is committed.
//
// The live side-by-side of real drawings is the owner's step, because it
// spends provider money; the commands for it are printed at the end and
// written out in docs/operations.md.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/prompts"
)

const (
	defaultSVGDir = "/tmp/sb-test-report/svg"
	defaultSource = "testdata/stories/a-christmas-carol.txt"
)

func main() {
	oldPath := flag.String("old", "", "old prompt file (default: git show HEAD:prompts/illustrations.md)")
	sourcePath := flag.String("source", defaultSource, "source text for the rendered request")
	oldSVG := flag.String("old-svg", defaultSVGDir, "directory of pre-T9.24 cleaned SVGs (empty to skip)")
	newSVG := flag.String("new-svg", "", "directory of post-T9.24 cleaned SVGs (empty until the live run)")
	writeBodies := flag.String("write-bodies", "", "directory to write old-body.json and new-body.json")
	flag.Parse()

	oldPrompt := readOldPrompt(*oldPath)
	source := readSource(*sourcePath)

	fmt.Printf("prompt  old %6d B  %s\n", len(oldPrompt), promptVersion(oldPrompt))
	fmt.Printf("prompt  new %6d B  %s\n", len(prompts.Illustrations), prompts.IllustrationsVersion)
	fmt.Printf("source       %6d B  %s\n\n", len(source), *sourcePath)

	capture := &captureTransport{}
	oldBody := renderBody(capture, oldPrompt, source)
	newBody := renderBody(capture, prompts.Illustrations, source)
	fmt.Printf("request old %7d B  reasoning=%s\n", len(oldBody), effortOf(oldBody))
	fmt.Printf("request new %7d B  reasoning=%s  (+%d B)\n\n", len(newBody), effortOf(newBody), len(newBody)-len(oldBody))

	fmt.Println("style directives (layers, gradient, palette, posture/costume, canvas, budget):")
	fmt.Printf("  old %d/%d\n", countDirectives(oldPrompt), len(styleDirectives))
	fmt.Printf("  new %d/%d\n\n", countDirectives(prompts.Illustrations), len(styleDirectives))

	if *writeBodies != "" {
		if err := os.MkdirAll(*writeBodies, 0o755); err != nil {
			fail(err)
		}
		if err := os.WriteFile(filepath.Join(*writeBodies, "old-body.json"), oldBody, 0o644); err != nil {
			fail(err)
		}
		if err := os.WriteFile(filepath.Join(*writeBodies, "new-body.json"), newBody, 0o644); err != nil {
			fail(err)
		}
		fmt.Printf("wrote %s/{old,new}-body.json\n\n", *writeBodies)
	}

	var before, after svgSummary
	if *oldSVG != "" {
		before = inspectSVGDir(*oldSVG)
	}
	if *newSVG != "" {
		after = inspectSVGDir(*newSVG)
	}
	if *oldSVG != "" && *newSVG != "" {
		fmt.Printf("\nBEFORE %s: %s\n", *oldSVG, before.line())
		fmt.Printf("AFTER  %s: %s\n", *newSVG, after.line())
	}

	_, _ = io.WriteString(os.Stdout, `
Live side-by-side (owner, spends provider money):
  1. Import + precompute A Christmas Carol (overview only):
       SUBQ_API_KEY=... SAGABREAKER_RATES_NANOS=input,cached,output \
         go run ./scripts/corpus -execute -precompute -edition a-christmas-carol -budget-nanos <N>
  2. Run the illustrations stage for that analysis/session. No HTTP or CLI
     trigger is committed: wire atlas.IllustrationsStageName into
     extraStageOrder (internal/httpapi/provision.go) in a throwaway
     worktree, or call atlas.Service.RunIllustrations from a Go harness.
  3. Dump the drawings (whole-book rows live in through_chapter = 0):
       mkdir -p /tmp/sb-t924/svg
       sqlite3 -noheader /data/sagabreaker/sagabreaker.db \
         "select stable_id,hex(svg) from illustrations where through_chapter=0 and analysis_id='<analysis-id>'" |
       while IFS='|' read -r id hex; do printf '%s' "$hex" | xxd -r -p > "/tmp/sb-t924/svg/$id.svg"; done
     They are also served by GET .../atlas/illustrations?analysis_id=...
  4. Compare:
       go run ./scripts/illustrations-compare -old-svg /tmp/sb-test-report/svg \
         -new-svg /tmp/sb-t924/svg -write-bodies /tmp/sb-t924/requests
     What to compare: per-drawing cleaned bytes (4-16 KB target; the old
     run was 0.6-1.0 KB), gradients and layer groups, the same palette
     across chapters, no dark/light flip between adjacent scenes,
     posture/costume matching each caption and quote, and the stage's
     evidence counts plus reported reasoning/output tokens.`)
}

// styleDirectives are the phrases that mark the richer drawing style.
var styleDirectives = []string{
	"background", "middle ground", "foreground", "<linearGradient>",
	"Ink and Lamplight", "posture and costume", `viewBox "0 0 320 200"`,
	"4 KB to 16 KB",
}

func countDirectives(body string) int {
	n := 0
	for _, d := range styleDirectives {
		if strings.Contains(body, d) {
			n++
		}
	}
	return n
}

func promptVersion(prompt string) string {
	sum := sha256.Sum256([]byte(prompt))
	return "illustrations-v" + hex.EncodeToString(sum[:])[:12]
}

func readOldPrompt(path string) string {
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			fail(err)
		}
		return string(raw)
	}
	out, err := exec.Command("git", "show", "HEAD:prompts/illustrations.md").Output()
	if err != nil {
		fail(fmt.Errorf("read old prompt from git (pass -old): %w", err))
	}
	return string(out)
}

func readSource(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		fail(fmt.Errorf("read source (pass -source): %w", err))
	}
	// A request needs the whole source; the compare only needs a real one.
	if len(raw) > 200_000 {
		raw = raw[:200_000]
	}
	return string(raw)
}

// captureTransport keeps every request body and answers with a valid local
// stream, so no network is involved.
type captureTransport struct{ bodies [][]byte }

func (c *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	_ = r.Body.Close()
	c.bodies = append(c.bodies, body)
	envelope := []byte(`{"id":"resp_compare","status":"completed","usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":0},"output_tokens":24,"output_tokens_details":{"reasoning_tokens":8},"total_tokens":124},"output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"{\"name\":\"ok\"}"}]}]}`)
	return savant.StreamFixture("req_compare", envelope), nil
}

func renderBody(capture *captureTransport, prompt, source string) []byte {
	client, err := savant.New(savant.Config{APIKey: "offline-compare", Transport: capture})
	if err != nil {
		fail(err)
	}
	req := savant.Request{
		Instructions: prompt,
		Edition:      "edition-hash-fixture",
		Source:       source,
		Task: "Whole-book illustration request: chapters 1-5 (batch 1 of 1). Draw one scene for each unit:\n" +
			"- chapter 1\n- chapter 2\n- chapter 3\n- chapter 4\n- chapter 5\n" +
			"Return at most 5 scenes, one per unit above, each with a chapter inside 1-5, a verbatim quote from that chapter, and a cleaned drawing.",
		CacheKey:        "illustrations-compare",
		MaxOutputTokens: 32768,
		// The illustrations stage now asks for medium effort. Hold it
		// constant across the A/B so only the prompt differs.
		ReasoningEffort: savant.ReasoningEffortMedium,
		Schema: &savant.Schema{Name: "compare", Definition: []byte(
			`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`)},
	}
	if _, err := client.Do(context.Background(), req, nil); err != nil {
		fail(err)
	}
	return capture.bodies[len(capture.bodies)-1]
}

var effortRe = regexp.MustCompile(`"reasoning":\{"effort":"([a-z]+)"\}`)

func effortOf(body []byte) string {
	if m := effortRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return "?"
}

var hexColourRe = regexp.MustCompile(`#[0-9a-fA-F]{3,8}`)

type svgFile struct {
	name                        string
	raw, clean, elements, paths int
	gradients, groups, texts    int
	colours                     int
}

type svgSummary struct {
	files                []svgFile
	failed               int
	min, max, totalClean int
	gradients, inBudget  int
}

func (s svgSummary) line() string {
	if len(s.files) == 0 {
		return "no readable SVG files"
	}
	avg := s.totalClean / len(s.files)
	return fmt.Sprintf("%d files, cleaned %d-%d B (avg %d), %d with a gradient, %d within 4-16 KB, %d rejected",
		len(s.files), s.min, s.max, avg, s.gradients, s.inBudget, s.failed)
}

func inspectSVGDir(dir string) svgSummary {
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Printf("SVG dir %s: %v\n", dir, err)
		return svgSummary{}
	}
	var out svgSummary
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".svg") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			out.failed++
			continue
		}
		clean, err := atlas.CleanSVG(string(raw))
		if err != nil {
			out.failed++
			fmt.Printf("  %-32s REJECTED  %v\n", e.Name(), err)
			continue
		}
		f := svgFile{
			name: e.Name(), raw: len(raw), clean: len(clean),
			elements:  strings.Count(clean, "<"),
			gradients: strings.Count(clean, "<linearGradient"),
			groups:    strings.Count(clean, "<g"),
			paths:     strings.Count(clean, "<path"),
			texts:     strings.Count(clean, "<text"),
			colours:   len(uniqueMatches(hexColourRe, clean)),
		}
		fmt.Printf("  %-32s raw %6d B  clean %6d B  elements %3d  gradients %d  groups %2d  paths %3d  colours %d\n",
			f.name, f.raw, f.clean, f.elements, f.gradients, f.groups, f.paths, f.colours)
		if out.min == 0 || f.clean < out.min {
			out.min = f.clean
		}
		if f.clean > out.max {
			out.max = f.clean
		}
		out.totalClean += f.clean
		if f.gradients > 0 {
			out.gradients++
		}
		if f.clean >= 4*1024 && f.clean <= 16*1024 {
			out.inBudget++
		}
		out.files = append(out.files, f)
	}
	sort.Slice(out.files, func(i, j int) bool { return out.files[i].name < out.files[j].name })
	return out
}

func uniqueMatches(re *regexp.Regexp, s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllString(s, -1) {
		low := strings.ToLower(m)
		if !seen[low] {
			seen[low] = true
			out = append(out, low)
		}
	}
	return out
}

func fail(err error) {
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "illustrations-compare:", err)
	os.Exit(1)
}
