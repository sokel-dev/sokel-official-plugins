package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type interruptedBody struct {
	io.Reader
}

func (interruptedBody) Close() error { return nil }

type failedRead struct{}

func (failedRead) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func responseFixture(status int, body string, interrupted bool) *es {
	reader := io.Reader(strings.NewReader(body))
	if interrupted {
		reader = io.MultiReader(reader, failedRead{})
	}
	return &es{
		base: "https://es.example.test",
		hc: &http.Client{Transport: fixtureTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: interruptedBody{reader}}, nil
		})},
	}
}

func TestSearchRejectsInvalidOrPartialResponse(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		interrupted bool
	}{
		{"interrupted body", `{"hits":{"hits":[]}}`, true},
		{"truncated JSON", `{"hits":`, false},
		{"null JSON", `null`, false},
		{"wrong response shape", `{}`, false},
		{"failed shards", `{"hits":{"hits":[]},"_shards":{"failed":1}}`, false},
		{"timed out", `{"hits":{"hits":[]},"timed_out":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := responseFixture(200, tc.body, tc.interrupted)
			_, err := e.read(t.Context(), http.MethodPost, "/kb/_search", nil)
			if err == nil {
				t.Fatal("invalid or incomplete search response was accepted")
			}
			if tc.interrupted && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("underlying read error was lost: %v", err)
			}
		})
	}
}

func TestReadOfMissingIndexFixture(t *testing.T) {
	e := responseFixture(404, `{"error":{"type":"index_not_found_exception"},"status":404}`, false)
	got, err := e.read(t.Context(), http.MethodPost, "/kb/_search", nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("missing index must read as empty: %v, %v", got, err)
	}

	e = responseFixture(502, `{"error":{"type":"index_not_found_exception"},"status":404}`, false)
	if _, err := e.read(t.Context(), http.MethodPost, "/kb/_search", nil); err == nil {
		t.Fatal("gateway error was reported as an empty result")
	}
}

func TestBulkRequiresSuccessfulItemReceipts(t *testing.T) {
	lines := []any{map[string]any{"index": map[string]any{"_id": "chunk"}}, map[string]any{"content": "fixture"}}
	for _, tc := range []struct {
		name, payload string
		ok            bool
	}{
		{"complete", `{"errors":false,"items":[{"index":{"_id":"chunk","status":201}}]}`, true},
		{"malformed", `{"errors":false,"items":[`, false},
		{"missing flag", `{"items":[{"index":{"_id":"chunk","status":201}}]}`, false},
		{"missing item", `{"errors":false,"items":[]}`, false},
		{"failed item", `{"errors":true,"items":[{"index":{"_id":"chunk","status":400,"error":{"reason":"invalid vector"}}}]}`, false},
		{"inconsistent failure flag", `{"errors":false,"items":[{"index":{"_id":"chunk","status":400}}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := responseFixture(200, tc.payload, false).bulk(t.Context(), lines)
			if (err == nil) != tc.ok {
				t.Fatalf("expected success=%v, got %v", tc.ok, err)
			}
		})
	}
}

func TestDeleteDocRequiresCompleteResponse(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"complete", `{"timed_out":false,"version_conflicts":0,"failures":[]}`, true},
		{"incomplete receipt", `{}`, false},
		{"conflicts", `{"timed_out":false,"version_conflicts":1,"failures":[]}`, false},
		{"timed out", `{"timed_out":true,"version_conflicts":0,"failures":[]}`, false},
		{"failures", `{"timed_out":false,"version_conflicts":0,"failures":[{"cause":{"reason":"write failed"}}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := responseFixture(200, tc.body, false).deleteDoc(t.Context(), "kb", "doc", "true")
			if (err == nil) != tc.ok {
				t.Fatalf("expected success=%v, got %v", tc.ok, err)
			}
		})
	}
}
