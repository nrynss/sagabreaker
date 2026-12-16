package atlas

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

const longSource = "Chapter I. Karna\nThe old man spoke of wars. Karnataka is far away. \"I am Karna,\" he said. Nobody heard.\n" +
	"Chapter II\nDrona taught the boys. Karna went home.\nChapter III\nDrona taught the boys. Vyasa wrote it down, they say."

const longAnswer = `{"characters":[
 {"key":"c1","name":"Karna","other_names":[{"name":"Vasusena","quote":"They called him Vasusena."}]},
 {"key":"c2","name":"Drona","other_names":[]},
 {"key":"c3","name":"Karna","other_names":[]},
 {"key":"c4","name":"Hamlet","other_names":[]},
 {"key":"c5","name":"Vyasa","other_names":[]}],
 "events":[
 {"character_keys":["c1","c3"],"key":"e1","kind":"choice","quote":"Karna went home.","title":"Karna leaves"},
 {"character_keys":["c1"],"key":"e2","kind":"choice","quote":"Karna wept at the gate.","title":"Invented"}],
 "threads":[{"key":"t1","quote":"Vyasa wrote it down, they say.","title":"Who wrote it"}]}`

func longDoc(t *testing.T, source string) *ingest.Document {
	t.Helper()
	doc, err := ingest.Paste(source)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestLongReplyKeepsOnlyWhatTheTextHolds(t *testing.T) {
	doc := longDoc(t, longSource)
	raw, err := fromLongReply(doc, 3, []byte(longAnswer))
	if err != nil {
		t.Fatal(err)
	}
	out, err := transformOverview("a", doc, 3, 0, raw)
	if err != nil {
		t.Fatal(err)
	}
	ov, _, _, err := parsePublished("a", doc, 3, 0, out)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range ov.Characters {
		names = append(names, c.Name)
		if len(c.Aliases) != 0 {
			t.Fatalf("invented other name kept: %+v", c)
		}
	}
	// The second Karna is joined to the first; Hamlet is not in the text.
	if strings.Join(names, " ") != "Karna Drona Vyasa" {
		t.Fatal(names)
	}
	if k := ov.Characters[0]; k.FirstChapter != 1 || k.FirstQuote != `"I am Karna," he said.` {
		t.Fatalf("%+v", k)
	}
	// The same sentence stands in two chapters; the first one counts.
	if d := ov.Characters[1]; d.FirstChapter != 2 || d.FirstQuote != "Drona taught the boys." {
		t.Fatalf("%+v", d)
	}
	if len(ov.Beats) != 1 || len(ov.Beats[0].CharacterIDs) != 1 || len(ov.Threads) != 1 {
		t.Fatalf("%+v", ov)
	}
}

func TestFirstMentionStaysInsideTheLimit(t *testing.T) {
	doc := longDoc(t, longSource)
	if m, ok := firstMention(doc, 2, "Vyasa"); ok {
		t.Fatalf("found past the limit: %+v", m)
	}
	// A sentence that stands twice in its chapter needs its neighbours.
	doc = longDoc(t, "Chapter I\nIt rained. Bhima ate. It snowed. Bhima ate. All slept.")
	m, ok := firstMention(doc, 1, "Bhima")
	if !ok || m.Quote != "Bhima ate." || m.Before == "" {
		t.Fatalf("%+v %v", m, ok)
	}
	// Text without sentence ends is cut between words.
	doc = longDoc(t, "Chapter I\n"+strings.Repeat("éa word ", 200)+"Kunti "+strings.Repeat("word éa ", 200))
	m, ok = firstMention(doc, 1, "Kunti")
	if !ok || len(m.Quote) > 2*mentionBytes+len("Kunti") || !strings.Contains(m.Quote, "word Kunti word") {
		t.Fatalf("%+v %v", m, ok)
	}
	if res, err := evidence.Resolve(doc, 1, m); err != nil || res.Status != evidence.Exact {
		t.Fatal(res, err)
	}
}

// A text past the threshold is sent the smaller request, once.
func TestVeryLongTextGetsSmallerRequest(t *testing.T) {
	source := longSource + "\nChapter IV\n" + strings.Repeat("The river went on and the wind went on.\n", 2*longTextTokens*3/2/40+60000)
	h := newHarness(t, &fakeTransport{handler: func(_ int, body []byte) string {
		if !strings.Contains(string(body), longSchemaName) {
			t.Error("ordinary request sent")
		}
		return longAnswer
	}})
	_, analysisID, session := h.book(t, "reader", []byte(source))
	res, err := h.svc.Run(t.Context(), "reader", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Overview.Characters) != 3 || len(res.Overview.Beats) != 1 {
		b, _ := json.Marshal(res.Overview)
		t.Fatalf("%s", b)
	}
	again, err := h.svc.Run(t.Context(), "reader", analysisID, session)
	if err != nil || !again.CacheHit {
		t.Fatal("stored overview not reused", err)
	}
	// A whole-book text past the one-call size is still eligible: the
	// detail stages read it in parts.
	if _, eligible, err := h.svc.ExtraStagesEligible(t.Context(), "reader", session); err != nil || !eligible {
		t.Fatalf("ExtraStagesEligible = %v, %v; want true for >2M text read in parts", eligible, err)
	}
}
