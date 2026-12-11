package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeRejectsMultipleJSONValues(t *testing.T) {
	for _, body := range []string{
		`{"name":"first"} {"name":"second"}`,
		`{"name":"first"} trailing`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		var payload map[string]string
		if err := decode(req, &payload); err == nil {
			t.Fatalf("decode accepted trailing content %q", body)
		}
	}
}

func TestDecodeAcceptsSingleJSONValue(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"single"}`))
	var payload map[string]string
	if err := decode(req, &payload); err != nil {
		t.Fatalf("decode rejected valid JSON: %v", err)
	}
	if payload["name"] != "single" {
		t.Fatalf("decoded payload = %#v", payload)
	}
}

func TestCORSUsesExactOriginAllowlist(t *testing.T) {
	t.Setenv("CORS_ORIGIN", "https://app.example, https://admin.example")
	called := false
	handler := cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	allowed := httptest.NewRecorder()
	allowedReq := httptest.NewRequest(http.MethodGet, "/", nil)
	allowedReq.Header.Set("Origin", "https://app.example")
	handler.ServeHTTP(allowed, allowedReq)
	if allowed.Header().Get("Access-Control-Allow-Origin") != "https://app.example" {
		t.Fatalf("allowed origin header = %q", allowed.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(allowed.Header().Get("Vary"), "Origin") {
		t.Fatal("expected Vary: Origin")
	}
	if !called {
		t.Fatal("allowed request did not reach handler")
	}

	called = false
	blocked := httptest.NewRecorder()
	blockedReq := httptest.NewRequest(http.MethodOptions, "/", nil)
	blockedReq.Header.Set("Origin", "https://evil.example")
	handler.ServeHTTP(blocked, blockedReq)
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("blocked preflight status = %d, want 403", blocked.Code)
	}
	if blocked.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("blocked origin received an allow-origin header")
	}
	if called {
		t.Fatal("blocked preflight reached handler")
	}
}
