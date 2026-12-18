package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSurVideoCallbackCheckIsScoped(t *testing.T) {
	token := strings.Repeat("ab", 24)
	innerPath := surVideoCallbackCheckPrefix + token
	body := `{"id":"cgt-test","status":"succeeded"}`
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != innerPath || string(raw) != body ||
			r.Header.Get("X-SurVideo-Callback-ID") != "cgt-test.succeeded" ||
			r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected callback sink request: %v %s", err, r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer receiver.Close()
	router := gin.New()
	registerSurVideoCallbackCheck(router, receiver.URL, token)
	for _, tc := range []struct {
		method, route, input string
		status               int
	}{
		{"POST", surVideoPrefix + innerPath, body, 503},
		{"POST", surVideoPrefix + surVideoCallbackCheckPrefix + strings.Repeat("cd", 24), body, 404},
		{"GET", surVideoPrefix + innerPath, "", 404},
		{"POST", surVideoPrefix + innerPath, strings.Repeat("x", 32769), 413},
	} {
		req := httptest.NewRequest(tc.method, tc.route, strings.NewReader(tc.input))
		req.Header.Set("X-SurVideo-Callback-ID", "cgt-test.succeeded")
		req.Header.Set("Authorization", "Bearer should-not-forward")
		req.Header.Set("Cookie", "test=should-not-forward")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("got %d, want %d for %s", w.Code, tc.status, tc.method)
		}
	}
	for _, config := range [][2]string{{"", ""}, {"http://192.0.2.1:1234", token}, {receiver.URL, "invalid"}} {
		router := gin.New()
		registerSurVideoCallbackCheck(router, config[0], config[1])
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", surVideoPrefix+innerPath, strings.NewReader(body)))
		if w.Code != 404 {
			t.Fatalf("callback path enabled for unavailable configuration: %d", w.Code)
		}
	}
}
