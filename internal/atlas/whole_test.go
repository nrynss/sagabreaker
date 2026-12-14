package atlas

import (
	"encoding/json"
	"testing"

	"github.com/nrynss/sagabreaker/internal/ingest"
)

// For the whole work a wrong chapter number or one ungrounded character must
// not cost a beat whose quote is in the book. Under a limit both still do: the
// ungrounded name may be one the reader has not met.
func TestWholeWorkKeepsGoodBeats(t *testing.T) {
	doc, err := ingest.Paste("Chapter I\nMina rang the bell. Teo slept on the stair.\nChapter II\nVale lied to everyone.")
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"characters":[
 {"key":"c1","name":"Mina","unresolved":false,"aliases":[],"first_quote":"Mina rang the bell.","first_chapter":9,"first_before":"","first_after":""},
 {"key":"c2","name":"Lucia","unresolved":false,"aliases":[],"first_quote":"Teo slept on the stair.","first_chapter":1,"first_before":"","first_after":""}],
 "beats":[{"key":"b1","title":"The bell rings","kind":"discovery","chapter":9,"reveal_chapter":9,"character_keys":["c1","c2"],"thread_keys":["t1"],"quote":"Mina rang the bell.","before":"","after":""}],
 "threads":[{"key":"t1","title":"The bell","quote":"Mina rang the bell.","chapter":9,"before":"","after":""}]}`)

	out, err := transformOverview("a", doc, 2, 0, raw)
	if err != nil {
		t.Fatal(err)
	}
	ov, _, _, err := parsePublished("a", doc, 2, 0, out)
	if err != nil {
		t.Fatal("published overview does not validate again: ", err)
	}
	if len(ov.Characters) != 1 || len(ov.Beats) != 1 || len(ov.Threads) != 1 {
		t.Fatalf("%+v", ov)
	}
	if b := ov.Beats[0]; b.Chapter != 1 || b.RevealChapter != 1 || len(b.CharacterIDs) != 1 || b.CharacterIDs[0] != ov.Characters[0].ID {
		t.Fatalf("%+v", b)
	}

	// The same answer with usable chapter numbers, under a limit.
	var m map[string][]map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["characters"][0]["first_chapter"], m["beats"][0]["chapter"], m["beats"][0]["reveal_chapter"], m["threads"][0]["chapter"] = 1, 1, 1, 1
	limited, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	doc.Chapters = doc.Chapters[:1]
	out, err = transformOverview("a", doc, 1, 1, limited)
	if err != nil {
		t.Fatal(err)
	}
	ov, _, _, err = parsePublished("a", doc, 1, 1, out)
	if err != nil || len(ov.Beats) != 0 {
		t.Fatalf("limited beats %+v %v, want the beat dropped", ov.Beats, err)
	}
}
