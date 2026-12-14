package store

import (
	"slices"
	"sync"

	"github.com/nrynss/sagabreaker/internal/ingest"
)

const (
	// keepDocumentBytes is the size from which an indexed book is kept.
	keepDocumentBytes = 1 << 20
	// keptDocumentsBytes bounds the text of all kept books together.
	keptDocumentsBytes = 96 << 20
)

// documentCache keeps recently read long books in memory. Originals never
// change, so an entry cannot be out of date. Callers check that the reader may
// see the work first, and erasing a work drops it.
type documentCache struct {
	mu   sync.Mutex
	docs []keptDocument // Most recently used last.
}

type keptDocument struct {
	work string
	doc  *ingest.Document
}

func (c *documentCache) get(work, edition string) *ingest.Document {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.docs, func(k keptDocument) bool { return k.work == work && k.doc.EditionHash == edition })
	if i < 0 {
		return nil
	}
	k := c.docs[i]
	c.docs = append(slices.Delete(c.docs, i, i+1), k)
	return k.doc.Clone()
}

func (c *documentCache) put(work string, doc *ingest.Document) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.docs = slices.DeleteFunc(c.docs, func(k keptDocument) bool { return k.work == work })
	c.docs = append(c.docs, keptDocument{work, doc})
	total := 0
	for _, k := range c.docs {
		total += k.doc.Body.End
	}
	for total > keptDocumentsBytes {
		total -= c.docs[0].doc.Body.End
		c.docs = slices.Delete(c.docs, 0, 1)
	}
}

func (c *documentCache) drop(work string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.docs = slices.DeleteFunc(c.docs, func(k keptDocument) bool { return k.work == work })
}
