package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesVueEntryForHistoryRoute(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/queries", nil)
	Handler("").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `id="app"`) {
		t.Fatal("Vue entry document was not served")
	}
}

func TestHandlerInjectsBaseHrefForSubpathDeployment(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/queries", nil)
	Handler("/mosdns").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `<base href="/mosdns/">`) {
		t.Fatalf("base href was not injected: %s", body)
	}
	if strings.Contains(body, `<base href="/mosdns/"><base`) {
		t.Fatalf("base href injected twice: %s", body)
	}
}
