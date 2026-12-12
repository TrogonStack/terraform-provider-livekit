package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

func TestRetryPolicy_429_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: 429}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on 429")
	}
}

func TestRetryPolicy_500_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: 500}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on 500")
	}
}

func TestRetryPolicy_502_Retries(t *testing.T) {
	resp := &http.Response{StatusCode: 502}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on 502")
	}
}

func TestRetryPolicy_501_DoesNotRetry(t *testing.T) {
	resp := &http.Response{StatusCode: 501}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if retry {
		t.Error("expected no retry on 501")
	}
}

func TestRetryPolicy_200_DoesNotRetry(t *testing.T) {
	resp := &http.Response{StatusCode: 200}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if retry {
		t.Error("expected no retry on 200")
	}
}

func TestRetryPolicy_404_DoesNotRetry(t *testing.T) {
	resp := &http.Response{StatusCode: 404}
	retry, err := retryPolicy(context.Background(), resp, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if retry {
		t.Error("expected no retry on 404")
	}
}

func TestRetryPolicy_ConnectionError_Retries(t *testing.T) {
	retry, err := retryPolicy(context.Background(), nil, io.ErrUnexpectedEOF)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !retry {
		t.Error("expected retry on connection error")
	}
}

func TestRetryPolicy_CancelledContext_DoesNotRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	retry, err := retryPolicy(ctx, nil, nil)
	if err == nil {
		t.Fatal("expected context error")
	}
	if retry {
		t.Error("expected no retry on cancelled context")
	}
}

func TestRejectedOnlyRetryPolicy(t *testing.T) {
	cases := []struct {
		name  string
		resp  *http.Response
		err   error
		retry bool
	}{
		{name: "429", resp: &http.Response{StatusCode: 429}, retry: true},
		{name: "500", resp: &http.Response{StatusCode: 500}},
		{name: "502", resp: &http.Response{StatusCode: 502}},
		{name: "200", resp: &http.Response{StatusCode: 200}},
		{name: "connection error", err: io.ErrUnexpectedEOF},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			retry, err := rejectedOnlyRetryPolicy(context.Background(), tc.resp, tc.err)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if retry != tc.retry {
				t.Errorf("expected retry=%v, got %v", tc.retry, retry)
			}
		})
	}
}

func TestPublicAPIDoer_PostIsNotRetriedOnServerError(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("failed to build request: %v", err)
	}
	resp, err := newPublicAPIDoer().Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = resp.Body.Close()
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected a POST answered with 500 to be sent once, got %d attempts", got)
	}
}

// GenerateKey and CreateWebhook are POST requests that are not idempotent: a
// retried 5xx could leave a second key or webhook behind.
func TestPublicAPIDoer_CreateCallsAreNotRetriedOnServerError(t *testing.T) {
	cases := map[string]func(ctx context.Context, client *public.Client) error{
		"GenerateKey": func(ctx context.Context, client *public.Client) error {
			_, err := client.GenerateKey(ctx, "p_test", "", false)
			return err
		},
		"CreateWebhook": func(ctx context.Context, client *public.Client) error {
			_, err := client.CreateWebhook(ctx, "p_test", oapi.ProjectServiceCreateWebhookJSONRequestBody{Url: ptrTo("https://example.com")})
			return err
		},
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(server.Close)

			client, err := public.New(server.URL, testSessionToken, oapi.WithHTTPClient(newPublicAPIDoer()))
			if err != nil {
				t.Fatalf("failed to create public API client: %v", err)
			}
			if err := call(t.Context(), client); err == nil {
				t.Fatal("expected the 500 to surface as an error")
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("expected one attempt, got %d", got)
			}
		})
	}
}
