package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/go-retryablehttp"
)

func newRetryableClient() *http.Client {
	return newRetryingClient(retryPolicy)
}

func newRetryingClient(policy retryablehttp.CheckRetry) *http.Client {
	client := retryablehttp.NewClient()
	client.RetryMax = 5
	client.CheckRetry = policy
	client.Logger = nil
	return client.StandardClient()
}

func retryPolicy(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return true, nil
	}
	if resp.StatusCode == 429 {
		return true, nil
	}
	if resp.StatusCode >= 500 && resp.StatusCode != 501 {
		return true, nil
	}
	return false, nil
}

// rejectedOnlyRetryPolicy retries only a 429, the one failure that guarantees the
// server did not act on the request. A transport error or a 5xx may arrive after
// the server already created something.
func rejectedOnlyRetryPolicy(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, nil
	}
	return resp.StatusCode == 429, nil
}

// publicAPIDoer sends Public API requests through a retrying client chosen by
// method. CreateProject, GenerateKey, and CreateWebhook are POST requests that are
// not idempotent (a retry could create a second project, key, or webhook), so
// POST requests only retry on 429.
type publicAPIDoer struct {
	idempotent    *http.Client
	nonIdempotent *http.Client
}

func newPublicAPIDoer() *publicAPIDoer {
	return &publicAPIDoer{
		idempotent:    newRetryingClient(retryPolicy),
		nonIdempotent: newRetryingClient(rejectedOnlyRetryPolicy),
	}
}

func (d *publicAPIDoer) Do(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost {
		return d.nonIdempotent.Do(req)
	}
	return d.idempotent.Do(req)
}
