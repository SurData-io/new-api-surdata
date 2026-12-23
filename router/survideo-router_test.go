package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func TestSurVideoUnauthorizedProtocol(t *testing.T) {
	t.Setenv("SURVIDEO_PILOT_URL", "http://127.0.0.1:18247")
	t.Setenv("SURVIDEO_PILOT_CHANNEL_ID", "6")
	t.Setenv("SURVIDEO_PILOT_USER_IDS", "101")
	t.Setenv("SURVIDEO_PILOT_GATEWAY_KEY", "fixture-only-key")
	t.Setenv("SURVIDEO_PILOT_CALLBACK_CHECK_ORIGIN", "")
	t.Setenv("SURVIDEO_PILOT_CALLBACK_CHECK_TOKEN", "")
	r := gin.New()
	r.Use(middleware.RequestId())
	SetSurVideoRouter(r)
	r.GET("/control-auth", middleware.TokenAuth(), func(c *gin.Context) {
		t.Error("unauthorized control request reached handler")
	})
	for _, tc := range []struct {
		method, path, wantCode, wantType string
	}{
		{"POST", surVideoPrefix + surVideoTasks, "AuthenticationError", "Unauthorized"},
		{"GET", surVideoPrefix + surVideoTasks, "AuthenticationError", "Unauthorized"},
		{"DELETE", surVideoPrefix + surVideoTasks + "/cgt-fixture", "AuthenticationError", "Unauthorized"},
		{"GET", surVideoTasks, "AuthenticationError", "Unauthorized"},
		{"DELETE", surVideoTasks + "/cgt-fixture", "AuthenticationError", "Unauthorized"},
		{"POST", surVideoV8Path, "AuthenticationError", "Unauthorized"},
		{"GET", surVideoV8Path + "/cgt-fixture", "AuthenticationError", "Unauthorized"},
		{"POST", surVideoPrefix + surVideoV8Path, "AuthenticationError", "Unauthorized"},
		{"GET", surVideoPrefix + surVideoV1LegacyPath + "/cgt-fixture", "AuthenticationError", "Unauthorized"},
		{"GET", "/control-auth", "", "new_api_error"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Request-ID", "untrusted-client-id")
		r.ServeHTTP(w, req)
		var result struct {
			Error map[string]string `json:"error"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &result)
		if w.Code != http.StatusUnauthorized || err != nil || result.Error["code"] != tc.wantCode ||
			result.Error["type"] != tc.wantType || result.Error["message"] == "" {
			t.Fatalf("%s %s: unexpected HTTP %d body %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if tc.wantType == "Unauthorized" {
			id := w.Header().Get("X-Request-ID")
			if id == "" || id == "untrusted-client-id" || id != w.Header().Get(common.RequestIdKey) ||
				!strings.Contains(result.Error["message"], id) {
				t.Fatalf("%s %s: request ID mismatch", tc.method, tc.path)
			}
			if value, present := result.Error["param"]; !present || value != "" {
				t.Fatalf("%s: missing or invalid error param", tc.method)
			}
		} else if w.Header().Get("X-Request-ID") != "" {
			t.Fatalf("%s %s: unexpected Ark request ID header", tc.method, tc.path)
		}
	}
}

func TestSurVideoPilotForwarding(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream-Path", r.URL.Path)
		w.Header().Set("X-Upstream-Query", r.URL.RawQuery)
		w.Header().Set("X-Upstream-Owner", r.Header.Get("X-SurVideo-Owner"))
		w.Header().Set("X-Upstream-Request-Id", r.Header.Get(surVideoRequestIDHeader))
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") == "Bearer test-user" {
			t.Error("client credentials reached upstream")
		}
		if strings.HasPrefix(r.URL.Path, surVideoTasks) || strings.HasPrefix(r.URL.Path, surVideoAssets) ||
			strings.HasPrefix(r.URL.Path, surVideoV8Path) || strings.HasPrefix(r.URL.Path, surVideoV1LegacyPath) {
			if r.Header.Get("Authorization") != "Bearer bridge-secret" {
				t.Error("upstream gateway authentication missing")
			}
		} else if r.Header.Get("Authorization") != "" {
			t.Error("gateway credential attached to public download")
		}
		if r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusPartialContent)
		}
		if _, err := io.Copy(w, r.Body); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	origin, err := url.Parse(upstream.URL)
	if err != nil || !validSurVideoOrigin(origin) {
		t.Fatalf("invalid test origin %v: %v", origin, err)
	}
	router := gin.New()
	router.Use(middleware.RequestId())
	registerSurVideoRoutes(router, origin, "bridge-secret", func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer test-user" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set("id", 101)
		c.Next()
	}, func(c *gin.Context) bool { return c.GetHeader("X-Test-Deny") == "" })

	gateway := httptest.NewServer(router)
	defer gateway.Close()

	const id = "/cgt-id"
	const media = "/mock-media/example/video.mp4"
	for _, tc := range []struct {
		name, method, path, query, input, wantOwner string
		token, deny, rangeReq                       bool
		wantStatus                                  int
	}{
		{"submit", "POST", surVideoTasks, "", `{"payload":"unchanged"}`, "101", true, false, false, 200},
		{"get", "GET", surVideoTasks + id, "", "", "101", true, false, false, 200},
		{"v8 submit", "POST", surVideoV8Path, "", `{"model":"MiniMax-H3","prompt":"ok"}`, "101", true, false, false, 200},
		{"v8 get", "GET", surVideoV8Path + id, "", "", "101", true, false, false, 200},
		{"v1 legacy get", "GET", surVideoV1LegacyPath + id, "", "", "101", true, false, false, 200},
		{"list", "GET", surVideoTasks, "filter.task_ids=a&filter.task_ids=b", "", "101", true, false, false, 200},
		{"cancel or delete", "DELETE", surVideoTasks + id, "", "", "101", true, false, false, 200},
		{"missing key", "GET", surVideoTasks, "", "", "", false, false, false, 401},
		{"model denied", "GET", surVideoTasks, "", "", "", true, true, false, 403},
		{"asset import", "POST", surVideoAssets, "kind=image&project=test", "asset bytes", "101", true, false, false, 200},
		{"asset export with range", "GET", surVideoAssets + "/ast-test", "", "", "101", true, false, true, 206},
		{"asset delete", "DELETE", surVideoAssets + "/ast-test", "", "", "101", true, false, false, 200},
		{"anonymous asset export", "GET", surVideoAssets + "/ast-test", "", "", "", false, false, false, 401},
		{"asset channel denied", "POST", surVideoAssets, "kind=image&project=test", "asset bytes", "", true, true, false, 403},
		{"head download", "HEAD", media, "", "", "", false, false, false, 200},
		{"partial download", "GET", media, "", "", "", false, false, true, 206},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := surVideoPrefix + tc.path
			if tc.query != "" {
				path += "?" + tc.query
			}
			req, err := http.NewRequest(tc.method, gateway.URL+path, strings.NewReader(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-SurVideo-Owner", "999")
			req.Header.Set("Cookie", "secret=session")
			if tc.token {
				req.Header.Set("Authorization", "Bearer test-user")
			}
			if tc.deny {
				req.Header.Set("X-Test-Deny", "1")
			}
			if tc.rangeReq {
				req.Header.Set("Range", "bytes=0-511")
			}
			resp, err := gateway.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.wantStatus || resp.Header.Get("X-Upstream-Owner") != tc.wantOwner {
				t.Fatalf("got status/owner %d/%q, want %d/%q", resp.StatusCode, resp.Header.Get("X-Upstream-Owner"), tc.wantStatus, tc.wantOwner)
			}
			if tc.wantStatus < 300 {
				if strings.HasPrefix(tc.path, surVideoTasks) {
					id := resp.Header.Get("X-Request-ID")
					if id == "" || id != resp.Header.Get(common.RequestIdKey) || id != resp.Header.Get("X-Upstream-Request-Id") {
						t.Fatal("Ark response and forwarded request IDs differ")
					}
				}
				if resp.Header.Get("X-Upstream-Path") != tc.path || resp.Header.Get("X-Upstream-Query") != tc.query || string(body) != tc.input {
					t.Fatalf("request changed en route: %v %q", resp.Header, body)
				}
			}
		})
	}
}
