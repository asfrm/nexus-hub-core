package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAccess(t *testing.T) {
	key := "test-only-secret"
	h := protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), key)
	for _, tc := range []struct {
		token, origin string
		want          int
	}{{"", "", 401}, {key, "https://other.invalid", 403}, {key, "", 204}} {
		r := httptest.NewRequest("GET", "/ws", nil)
		r.Header.Set("X-Api-Key", tc.token)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}
