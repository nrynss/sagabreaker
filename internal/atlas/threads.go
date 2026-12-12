package atlas

import (
	"context"
	"strings"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Thread following over the published levels. A thread's membership is
// the union of the overview beats published as belonging to it and the
// detail layer's ordered thread links (detail beats and explicitly
// linked overview beats). Entries are returned in telling order —
// evidence passage chapter, then passage position — never in model
// order, and each entry carries the beat's recorded event when it has
// one. Thread status comes from the detail layer's overlay at the
// caller's limit only: a thread resolved by a later reveal is open (or
// has its earlier resolution) in a restricted projection, because the
// overlay row for that resolution does not exist at the restricted
// limit.

// ThreadStatus is the published status of a thread at one limit.
type ThreadStatus string

const (
	ThreadOpen     ThreadStatus = store.ThreadOpen
	ThreadResolved ThreadStatus = store.ThreadResolved
)

// ThreadView is one published thread with its status at the limit.
type ThreadView struct {
	ID                   string            `json:"id"`
	LocalKey             string            `json:"local_key,omitempty"`
	Title                string            `json:"title"`
	Chapter              int               `json:"chapter"`
	Quote                string            `json:"quote"`
	EvidenceID           string            `json:"evidence_id,omitempty"`
	Passage              *evidence.Passage `json:"passage,omitempty"`
	Status               ThreadStatus      `json:"status"`
	ResolvedChapter      int               `json:"resolved_chapter"`
	ResolutionEvidenceID string            `json:"resolution_evidence_id,omitempty"`
	ResolutionPassage    *evidence.Passage `json:"resolution_passage,omitempty"`
}

// ThreadEntry is one beat on a thread, in telling order.
type ThreadEntry struct {
	Ordinal int          `json:"ordinal"`
	Beat    StoryBeat    `json:"beat"`
	Event   *DetailEvent `json:"event,omitempty"`
}

// ThreadFollow is a thread plus its ordered membership.
type ThreadFollow struct {
	Thread  ThreadView    `json:"thread"`
	Entries []ThreadEntry `json:"entries"`
}

func threadViewFromCast(t Thread, stored store.StoredDetail) ThreadView {
	v := ThreadView{
		ID: t.ID, LocalKey: t.LocalKey, Title: t.Title, Chapter: t.Chapter,
		Quote: t.Quote, EvidenceID: t.EvidenceID, Passage: t.Passage,
		Status: ThreadOpen,
	}
	for _, st := range stored.Statuses {
		if st.ThreadID == t.ID {
			v.Status = ThreadStatus(st.Status)
			v.ResolvedChapter = st.ResolvedChapter
			v.ResolutionEvidenceID = st.EvidenceID
			v.ResolutionPassage = st.Passage
			break
		}
	}
	return v
}

// ThreadDetail returns one published thread and its status at the
// caller's limit, healing the detail layer first if needed. Through
// MUST be derived from the caller's session scope (see Get). Foreign,
// unknown and other-limit thread IDs are store.ErrNotFound.
func (s *Service) ThreadDetail(ctx context.Context, owner, analysisID string, through int, threadID string) (ThreadView, error) {
	if s == nil || s.db == nil {
		return ThreadView{}, store.ErrInvalid
	}
	if strings.TrimSpace(threadID) == "" {
		return ThreadView{}, store.ErrNotFound
	}
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return ThreadView{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return ThreadView{}, err
	}
	var ct *Thread
	for i := range ov.Threads {
		if ov.Threads[i].ID == threadID {
			ct = &ov.Threads[i]
			break
		}
	}
	if ct == nil {
		return ThreadView{}, store.ErrNotFound
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return ThreadView{}, err
	}
	_ = s.healDetail(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		return ThreadView{}, err
	}
	return threadViewFromCast(*ct, stored), nil
}

// FollowThread returns one thread's beats and events in telling order
// at the caller's limit. Through MUST be derived from the caller's
// session scope (see Get); a thread that only exists in a later
// (higher-limit) cast is ErrNotFound here, indistinguishable from an
// unknown thread.
func (s *Service) FollowThread(ctx context.Context, owner, analysisID string, through int, threadID string) (ThreadFollow, error) {
	if s == nil || s.db == nil {
		return ThreadFollow{}, store.ErrInvalid
	}
	if strings.TrimSpace(threadID) == "" {
		return ThreadFollow{}, store.ErrNotFound
	}
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return ThreadFollow{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return ThreadFollow{}, err
	}
	var ct *Thread
	for i := range ov.Threads {
		if ov.Threads[i].ID == threadID {
			ct = &ov.Threads[i]
			break
		}
	}
	if ct == nil {
		return ThreadFollow{}, store.ErrNotFound
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return ThreadFollow{}, err
	}
	_ = s.healDetail(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		return ThreadFollow{}, err
	}
	eb := eventsByBeat(stored.Events)
	overviewByID := make(map[string]Beat, len(ov.Beats))
	for _, b := range ov.Beats {
		overviewByID[b.ID] = b
	}
	detailByID := make(map[string]store.StoredDetailBeat, len(stored.Beats))
	for _, b := range stored.Beats {
		detailByID[b.ID] = b
	}
	seen := make(map[string]bool)
	validator := newDetailValidator(ov, stored)
	var beats []StoryBeat
	addOverview := func(id string) {
		k := store.BeatSourceOverview + ":" + id
		if seen[k] {
			return
		}
		if b, ok := overviewByID[id]; ok {
			seen[k] = true
			beats = append(beats, overviewBeatToStoryBeat(b))
		}
	}
	addDetail := func(id string) {
		k := store.BeatSourceDetail + ":" + id
		if seen[k] {
			return
		}
		// Fail closed per-beat: a stored detail beat whose parent
		// chain, participants or threads no longer validate against
		// the current cast is dropped, never surfaced with dangling
		// refs. The thread itself was verified above; a missing
		// thread is ErrNotFound before this point.
		if b, ok := detailByID[id]; ok && validator.valid(b) {
			seen[k] = true
			beats = append(beats, detailBeatToStoryBeat(b, eb))
		}
	}
	for _, b := range ov.Beats {
		for _, tid := range b.ThreadIDs {
			if tid == threadID {
				addOverview(b.ID)
			}
		}
	}
	for _, l := range stored.Links {
		if l.ThreadID != threadID {
			continue
		}
		switch l.BeatSource {
		case store.BeatSourceOverview:
			addOverview(l.BeatID)
		case store.BeatSourceDetail:
			addDetail(l.BeatID)
		}
	}
	sortStoryBeatsTelling(beats)
	entries := make([]ThreadEntry, 0, len(beats))
	for i, b := range beats {
		var ev *DetailEvent
		if b.Source == store.BeatSourceDetail {
			if found, ok := eb[b.ID]; ok {
				view := eventViewFromStored(found)
				ev = &view
			}
		}
		entries = append(entries, ThreadEntry{Ordinal: i, Beat: b, Event: ev})
	}
	return ThreadFollow{Thread: threadViewFromCast(*ct, stored), Entries: entries}, nil
}
