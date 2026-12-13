package privacy_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/httpapi"
	"github.com/nrynss/sagabreaker/internal/store"
)

// DELETE /works/{id}: owner-only (foreign is the shared 404), the
// book is gone afterwards, and a repeated DELETE by the owner is
// again 204 (the finished erasure is returned idempotently).
func TestHTTPDeleteWorkOwnerOnlyAndIdempotent(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mux, err := httpapi.Register(db)
	if err != nil {
		t.Fatal(err)
	}

	send := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, want int, what string) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("%s: got %d want %d: %s", what, w.Code, want, w.Body)
		}
	}

	upload := send("POST", "/works", chapterSource, nil)
	// The works route expects a text upload; set the type by retrying
	// properly if the plain-body form was rejected.
	if upload.Code != http.StatusCreated {
		r := httptest.NewRequestWithContext(ctx, "POST", "/works", strings.NewReader(chapterSource))
		r.Header.Set("Content-Type", "text/plain")
		upload = httptest.NewRecorder()
		mux.ServeHTTP(upload, r)
	}
	if upload.Code != http.StatusCreated {
		t.Fatalf("upload: %d: %s", upload.Code, upload.Body)
	}
	cookies := upload.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("upload issued no reader cookie")
	}
	cookie := cookies[0]
	var book struct {
		ID      string `json:"id"`
		Session string `json:"session"`
	}
	if err := json.Unmarshal(upload.Body.Bytes(), &book); err != nil || book.ID == "" || book.Session == "" {
		t.Fatalf("upload body %q: %v", upload.Body, err)
	}

	// Foreign delete (no cookie mints a different owner): 404, and
	// the book survives.
	expect(send("DELETE", "/works/"+book.ID, "", nil), http.StatusNotFound, "foreign DELETE")
	expect(send("POST", "/works/"+book.ID+"/open", "", cookie), http.StatusOK, "owner open before delete")
	expect(send("GET", "/works/"+book.ID+"/sessions/"+book.Session+"/source?revision=1&chapter=1", "", cookie), http.StatusOK, "source before delete")

	// Owner delete: 204, then every read surface is 404.
	expect(send("DELETE", "/works/"+book.ID, "", cookie), http.StatusNoContent, "owner DELETE")
	expect(send("POST", "/works/"+book.ID+"/open", "", cookie), http.StatusNotFound, "owner open after delete")
	expect(send("GET", "/works/"+book.ID+"/sessions/"+book.Session+"/source?revision=1&chapter=1", "", cookie), http.StatusNotFound, "source after delete")

	// Idempotent repeat by the owner.
	expect(send("DELETE", "/works/"+book.ID, "", cookie), http.StatusNoContent, "owner DELETE repeat")
}
