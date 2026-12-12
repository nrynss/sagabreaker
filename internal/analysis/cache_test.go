package analysis

import (
	"testing"

	"github.com/nrynss/sagabreaker/internal/savant"
)

func baseParts() StageKeyParts {
	return StageKeyParts{
		OwnerScope: "alice", WorkID: "work-1", EditionHash: "edition-1",
		SourceHash: SourceHashOf("source"), Model: savant.Model, Stage: "overview",
		StageVersion: "v1", PromptVersion: "overview-v1", SchemaName: "record",
		SchemaHash: SchemaHashOf(&savant.Schema{Name: "record", Definition: []byte(`{}`)}),
		RangeLo:    1, RangeHi: 8, Through: 0, RegistryHash: RegistryHashOf(nil),
	}
}

func mustKey(t *testing.T, p StageKeyParts) string {
	t.Helper()
	k, err := StageCacheKey(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(k) != 64 {
		t.Fatalf("key length %d", len(k))
	}
	return k
}

func TestStageKeySensitivity(t *testing.T) {
	base := mustKey(t, baseParts())
	if again := mustKey(t, baseParts()); again != base {
		t.Fatal("same parts must hash to the same key")
	}
	mutations := []struct {
		name string
		f    func(*StageKeyParts)
	}{
		{"owner", func(p *StageKeyParts) { p.OwnerScope = "bob" }},
		{"public scope", func(p *StageKeyParts) { p.OwnerScope = "public" }},
		{"work", func(p *StageKeyParts) { p.WorkID = "work-2" }},
		{"edition", func(p *StageKeyParts) { p.EditionHash = "edition-2" }},
		{"source", func(p *StageKeyParts) { p.SourceHash = SourceHashOf("other") }},
		{"model", func(p *StageKeyParts) { p.Model = "other-model" }},
		{"stage", func(p *StageKeyParts) { p.Stage = "cast" }},
		{"stage version", func(p *StageKeyParts) { p.StageVersion = "v2" }},
		{"prompt version", func(p *StageKeyParts) { p.PromptVersion = "overview-v2" }},
		{"schema name", func(p *StageKeyParts) { p.SchemaName = "other" }},
		{"schema hash", func(p *StageKeyParts) {
			p.SchemaHash = SchemaHashOf(&savant.Schema{Name: "record", Definition: []byte(`{"x":1}`)})
		}},
		{"range lo", func(p *StageKeyParts) { p.RangeLo = 2 }},
		{"range hi", func(p *StageKeyParts) { p.RangeHi = 9 }},
		{"reader limit", func(p *StageKeyParts) { p.Through = 3 }},
		{"registry", func(p *StageKeyParts) { p.RegistryHash = RegistryHashOf([]byte("cast")) }},
	}
	for _, m := range mutations {
		p := baseParts()
		m.f(&p)
		if k := mustKey(t, p); k == base {
			t.Errorf("mutation %q did not change the key", m.name)
		}
	}
	if _, err := StageCacheKey(StageKeyParts{}); err == nil {
		t.Fatal("empty parts must be refused")
	}
	// m3: prompt version and registry hash are required dimensions; a
	// blank value must not silently alias two different stages.
	p := baseParts()
	p.PromptVersion = ""
	if _, err := StageCacheKey(p); err == nil {
		t.Fatal("empty prompt version must be refused")
	}
	p = baseParts()
	p.RegistryHash = ""
	if _, err := StageCacheKey(p); err == nil {
		t.Fatal("empty registry hash must be refused")
	}
}

func TestOwnerScopeFor(t *testing.T) {
	cases := []struct {
		public  bool
		owner   string
		through int
		want    string
	}{
		{true, "alice", 0, "public"},
		{true, "alice", 3, "alice"},
		{false, "alice", 0, "alice"},
		{false, "alice", 3, "alice"},
	}
	for _, c := range cases {
		if got := OwnerScopeFor(c.public, c.owner, c.through); got != c.want {
			t.Errorf("%v = %q, want %q", c, got, c.want)
		}
	}
}

func TestSchemaAndRegistryHash(t *testing.T) {
	a := SchemaHashOf(&savant.Schema{Name: "record", Definition: []byte(`{"a":1}`)})
	b := SchemaHashOf(&savant.Schema{Name: "record", Definition: []byte(`{"a":2}`)})
	c := SchemaHashOf(&savant.Schema{Name: "other", Definition: []byte(`{"a":1}`)})
	if a == b || a == c {
		t.Fatal("schema hashes must differ")
	}
	if SchemaHashOf(nil) != "" {
		t.Fatal("nil schema must hash empty")
	}
	if RegistryHashOf([]byte("x")) == RegistryHashOf([]byte("y")) {
		t.Fatal("registry hashes must differ")
	}
}
