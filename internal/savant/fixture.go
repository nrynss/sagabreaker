package savant

import (
	"bufio"
	"bytes"
	"io/fs"
	"net/http"
)

// NewFixture serves synthetic HTTP responses from testdata/savant, with no
// credentials and no fallback to the network. The extraction record uses a
// single required string field named "name". Other schemas fail validation.
func NewFixture(files fs.FS) *Client {
	return &Client{transport: fixtureTransport{files}}
}

type fixtureTransport struct{ files fs.FS }

func (t fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	name := "extract.http"
	if req.Header.Get("Accept") == "text/event-stream" {
		name = "question.http"
	}
	raw, err := fs.ReadFile(t.files, name)
	if err != nil {
		return nil, err
	}
	return http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), req)
}
