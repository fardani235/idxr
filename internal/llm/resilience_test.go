package llm_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// statusServer answers every request with status and counts the requests.
func statusServer(t *testing.T, status int, header http.Header, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		io.Copy(io.Discard, r.Body)
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &count
}

func backendError(t *testing.T, err error) *llm.Error {
	t.Helper()
	var be *llm.Error
	if !errors.As(err, &be) {
		t.Fatalf("%v (%T) is not a *llm.Error", err, err)
	}
	return be
}

func remoteAt(t *testing.T, url, key string) *llm.Remote {
	t.Helper()
	remote, err := llm.NewRemote(url, key)
	if err != nil {
		t.Fatal(err)
	}
	return remote
}

func localAt(t *testing.T, url string) *llm.Local {
	t.Helper()
	local, err := llm.NewLocal(url)
	if err != nil {
		t.Fatal(err)
	}
	return local
}

// Task 1.1: every status has its class, a transient one is sent the full
// number of times, and anything else is sent once.
func TestStatusClasses(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	cases := []struct {
		status int
		class  llm.ErrorClass
	}{
		{408, llm.Transient}, {425, llm.Transient}, {429, llm.Transient},
		{500, llm.Transient}, {502, llm.Transient}, {503, llm.Transient}, {504, llm.Transient},
		{413, llm.TooLarge},
		{400, llm.Permanent}, {401, llm.Permanent}, {403, llm.Permanent}, {404, llm.Permanent},
		{409, llm.Permanent}, {422, llm.Permanent}, {501, llm.Permanent}, {505, llm.Permanent},
		{201, llm.Permanent}, {204, llm.Permanent},
		{301, llm.Permanent}, {302, llm.Permanent}, {307, llm.Permanent}, {308, llm.Permanent},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			srv, count := statusServer(t, c.status, http.Header{"Location": {"http://127.0.0.1:1/elsewhere"}}, `{"error":"no"}`)
			_, err := localAt(t, srv.URL).Embedder("m").Embed(context.Background(), []string{"text"})
			be := backendError(t, err)
			if be.Class != c.class || llm.ClassOf(err) != c.class || be.Status != c.status || be.Op != "embeddings" {
				t.Fatalf("class %v status %d op %q", be.Class, be.Status, be.Op)
			}
			want := 1
			if c.class == llm.Transient {
				want = llm.RetryAttempts
			}
			if got := int(count.Load()); got != want || be.Attempts != want {
				t.Fatalf("%d requests, %d attempts, want %d", got, be.Attempts, want)
			}
			if c.class != llm.Transient && strings.Contains(err.Error(), "attempts") {
				t.Fatalf("a single attempt is counted: %q", err)
			}
		})
	}
}

// Task 1.1: a failure without a response is transient, except the ones this
// tool causes itself or that cannot pass.
func TestTransportClasses(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()

	// Nothing listens: a network failure.
	gone := httptest.NewServer(http.NotFoundHandler())
	address := gone.URL
	gone.Close()
	_, err := localAt(t, address).Models(context.Background())
	be := backendError(t, err)
	if be.Class != llm.Transient || be.Status != 0 || be.Op != "models" || be.Attempts != llm.RetryAttempts {
		t.Fatalf("%+v", be)
	}
	if !strings.HasPrefix(err.Error(), fmt.Sprintf("after %d attempts: ", llm.RetryAttempts)) || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("%q", err)
	}

	// A connection that is closed without an answer.
	var hung atomic.Int32
	hangup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hung.Add(1)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer hangup.Close()
	_, err = localAt(t, hangup.URL).Models(context.Background())
	if be := backendError(t, err); be.Class != llm.Transient || int(hung.Load()) != llm.RetryAttempts {
		t.Fatalf("%+v after %d requests", be, hung.Load())
	}

	// An address that is not on this machine is refused by the dial hook. It
	// is a decision, so it is made once.
	for _, address := range []string{"192.0.2.1:80", "[2001:db8::1]:443", "not an address"} {
		refused := llm.LoopbackControl("tcp", address, nil)
		if refused == nil {
			t.Fatalf("%s was not refused", address)
		}
		// As the transport reports it: inside a dial error inside a URL error.
		wrapped := &url.Error{Op: "Post", URL: "http://example.invalid", Err: &net.OpError{Op: "dial", Net: "tcp", Err: refused}}
		if class := llm.ClassifyTransport(wrapped); class != llm.Permanent {
			t.Fatalf("a refused dial to %s is %v", address, class)
		}
	}
	if class := llm.ClassifyTransport(&url.Error{Op: "Post", URL: "http://example.invalid", Err: io.ErrUnexpectedEOF}); class != llm.Transient {
		t.Fatalf("a broken connection is %v", class)
	}

	// A certificate that is not trusted cannot become trusted by asking again.
	var served atomic.Int32
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) }))
	defer tlsSrv.Close()
	tlsSrv.Config.ErrorLog = nil
	_, err = remoteAt(t, tlsSrv.URL+"/v1", "sk-secret-value").Models(context.Background())
	be = backendError(t, err)
	if be.Class != llm.Permanent || be.Attempts != 1 || served.Load() != 0 {
		t.Fatalf("%+v, %d served: %v", be, served.Load(), err)
	}
	if strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatalf("the key is in %q", err)
	}
}

// Task 1.1: a context that ends is reported as the context's error, not as a
// backend failure, and nothing is sent after it.
func TestCancelledIsAContextError(t *testing.T) {
	srv := llmtest.NewServer(llmtest.EmbedModel("m"))
	defer srv.Close()
	local := localAt(t, srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := local.Models(ctx)
	if err != context.Canceled || llm.ClassOf(err) != llm.Cancelled {
		t.Fatalf("%v (%T)", err, err)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests after a cancel", n)
	}

	// A deadline reads as it always did and still is a deadline.
	srv.BlockTags = true
	defer close(srv.Release)
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = local.Models(ctx)
	var be *llm.Error
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "timed out" || errors.As(err, &be) || llm.ClassOf(err) != llm.Cancelled {
		t.Fatalf("%v (%T)", err, err)
	}
	if n := srv.Count("/api/tags"); n != 1 {
		t.Fatalf("%d requests for one deadline", n)
	}
}

// Task 1.1: a 200 that cannot be decoded is permanent and is asked for once.
func TestUnreadableSuccessIsNotRetried(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	for name, body := range map[string]string{
		"not JSON":    "<html>hello</html>",
		"cut short":   `{"models":[{"name":"a`,
		"wrong count": `{"embeddings":[], "data":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv, count := statusServer(t, 200, nil, body)
			local := localAt(t, srv.URL)
			_, err := local.Embedder("m").Embed(context.Background(), []string{"one"})
			if be := backendError(t, err); be.Class != llm.Permanent || be.Op != "embeddings" {
				t.Fatalf("%+v", be)
			}
			if name != "wrong count" {
				if _, err := local.Models(context.Background()); llm.ClassOf(err) != llm.Permanent {
					t.Fatalf("models: %v", err)
				}
				remote := remoteAt(t, srv.URL+"/v1", "")
				if _, err := remote.Models(context.Background()); llm.ClassOf(err) != llm.Permanent {
					t.Fatalf("remote models: %v", err)
				}
			}
			if _, err := remoteAt(t, srv.URL+"/v1", "").Embedder("m").Embed(context.Background(), []string{"one"}); llm.ClassOf(err) != llm.Permanent {
				t.Fatalf("remote embeddings: %v", err)
			}
			want := int32(4)
			if name == "wrong count" {
				want = 2
			}
			if count.Load() != want {
				t.Fatalf("%d requests for %d calls", count.Load(), want)
			}
		})
	}
}

// Task 1.2: Retry-After in seconds and as a date; anything else is absent.
func TestParseRetryAfter(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	defer llm.SetNow(at)()
	cases := []struct {
		value string
		want  time.Duration
	}{
		{"", 0},
		{"2", 2 * time.Second},
		{" 7 ", 7 * time.Second},
		{"0", 0},
		{"120", 2 * time.Minute},
		{"-5", 0},
		{"+5", 0},
		{"1.5", 0},
		{"2s", 0},
		{"soon", 0},
		{"0x10", 0},
		{"1e3", 0},
		{"５", 0}, // a full-width digit is not a digit here
		{"99999999999999999999999999", llm.MaxRetryAfter},
		{"9223372036854775807", llm.MaxRetryAfter},
		{strings.Repeat("9", 500), 0}, // too long to be a header worth reading
		{at.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{at.Add(90 * time.Second).Format(time.RFC850), 90 * time.Second},
		{at.Add(90 * time.Second).Format(time.ANSIC), 90 * time.Second},
		{at.Add(-time.Hour).Format(http.TimeFormat), 0},
		{at.Format(http.TimeFormat), 0},
		{at.AddDate(50, 0, 0).Format(http.TimeFormat), llm.MaxRetryAfter},
		{"Fri, 31 Feb 2026 10:00:00 GMT", 0},
		{"2026-12-04T10:01:00Z", 0},
	}
	for _, c := range cases {
		if got := llm.ParseRetryAfter(c.value); got != c.want {
			t.Errorf("Retry-After %q is %s, want %s", c.value, got, c.want)
		}
	}
}

// Task 2.1: the jittered delay stays between zero and its ceiling, and the
// ceiling doubles up to the cap.
func TestBackoffBounds(t *testing.T) {
	for n := 1; n <= 70; n++ {
		ceiling := llm.RetryMaxDelay
		if n <= 6 {
			ceiling = llm.RetryBaseDelay << (n - 1)
		}
		for _, jitter := range []float64{0, 0.25, 0.999999, 1, 5, -1} {
			restore := llm.SetRetryJitter(jitter)
			d := llm.Backoff(n)
			restore()
			if d < 0 || d > ceiling {
				t.Fatalf("attempt %d jitter %v: %s is outside 0..%s", n, jitter, d, ceiling)
			}
			if jitter == 1 && d != ceiling {
				t.Fatalf("attempt %d: the ceiling is %s, want %s", n, d, ceiling)
			}
			if jitter == 0 && d != 0 {
				t.Fatalf("attempt %d: no jitter waits %s", n, d)
			}
		}
	}
	// The real source stays inside the bounds as well.
	for i := 0; i < 2000; i++ {
		if d := llm.Backoff(3); d < 0 || d > 2*time.Second {
			t.Fatalf("%s", d)
		}
	}
	if llm.RetryAttempts != 4 || llm.RetryBaseDelay != 500*time.Millisecond || llm.RetryMaxDelay != 20*time.Second || llm.RetryMaxWait != 30*time.Second {
		t.Fatal("the retry policy is 4 attempts, 500 ms doubling, 20 s a wait, 30 s in total")
	}
}

// Task 2.1: the loop itself: how often, how long, and when it stops.
func TestRetryLoop(t *testing.T) {
	transient := func(after time.Duration) *llm.Error {
		return &llm.Error{Class: llm.Transient, Op: "models", Status: 503, RetryAfter: after, Err: errors.New("busy")}
	}
	run := func(jitter float64, fail func(n int) error) (calls int, waits []time.Duration, err error) {
		rec, restore := llm.RecordRetryWaits(jitter)
		defer restore()
		err = llm.Retry(context.Background(), func(context.Context) error {
			calls++
			return fail(calls)
		}, nil)
		return calls, rec.List(), err
	}

	// Four attempts, three waits, each at its ceiling with the jitter at one.
	calls, waits, err := run(1, func(int) error { return transient(0) })
	if calls != 4 || !reflect.DeepEqual(waits, []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}) {
		t.Fatalf("%d calls, waits %v", calls, waits)
	}
	if be := backendError(t, err); be.Attempts != 4 || err.Error() != "after 4 attempts: busy" {
		t.Fatalf("%q", err)
	}

	// Full jitter: the waits scale with the random number, down to nothing.
	if _, waits, _ = run(0.5, func(int) error { return transient(0) }); !reflect.DeepEqual(waits, []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second}) {
		t.Fatalf("waits %v", waits)
	}
	if _, waits, _ = run(0, func(int) error { return transient(0) }); !reflect.DeepEqual(waits, []time.Duration{0, 0, 0}) {
		t.Fatalf("waits %v", waits)
	}

	// A success after failures is a success, with nothing left of them.
	calls, _, err = run(1, func(n int) error {
		if n < 3 {
			return transient(0)
		}
		return nil
	})
	if calls != 3 || err != nil {
		t.Fatalf("%d calls, %v", calls, err)
	}

	// Anything that is not transient is returned at once.
	for _, class := range []llm.ErrorClass{llm.Permanent, llm.TooLarge, llm.Cancelled} {
		calls, waits, err = run(1, func(int) error { return &llm.Error{Class: class, Err: errors.New("no")} })
		if calls != 1 || len(waits) != 0 || err.Error() != "no" {
			t.Fatalf("%v: %d calls, waits %v, %q", class, calls, waits, err)
		}
	}
	plain := errors.New("not classified")
	if calls, _, err = run(1, func(int) error { return plain }); calls != 1 || err != plain {
		t.Fatalf("%d calls, %v", calls, err)
	}

	// The server's delay replaces the jittered one.
	if _, waits, _ = run(0, func(int) error { return transient(3 * time.Second) }); !reflect.DeepEqual(waits, []time.Duration{3 * time.Second, 3 * time.Second, 3 * time.Second}) {
		t.Fatalf("waits %v", waits)
	}
	// A delay at the cap is waited; the total budget then ends the loop.
	calls, waits, err = run(1, func(int) error { return transient(llm.RetryMaxDelay) })
	if calls != 2 || !reflect.DeepEqual(waits, []time.Duration{20 * time.Second}) || err.Error() != "after 2 attempts: busy" {
		t.Fatalf("%d calls, waits %v, %q", calls, waits, err)
	}
	// The total is never passed, whatever the server asks for.
	calls, waits, _ = run(1, func(int) error { return transient(15 * time.Second) })
	if calls != 3 || !reflect.DeepEqual(waits, []time.Duration{15 * time.Second, 15 * time.Second}) {
		t.Fatalf("%d calls, waits %v", calls, waits)
	}
	// A delay above the cap stops the loop before any wait, and is named.
	calls, waits, err = run(1, func(int) error { return transient(llm.RetryMaxDelay + time.Second) })
	if calls != 1 || len(waits) != 0 {
		t.Fatalf("%d calls, waits %v", calls, waits)
	}
	if got := err.Error(); got != "busy; the server asked to wait 21 seconds before another try, which is longer than the 20 seconds idxr waits" {
		t.Fatalf("%q", got)
	}
	// ... also after a retry, where the attempts come first.
	calls, _, err = run(1, func(n int) error {
		if n == 1 {
			return transient(0)
		}
		return transient(time.Hour)
	})
	if calls != 2 || !strings.HasPrefix(err.Error(), "after 2 attempts: busy; the server asked to wait 3600 seconds") {
		t.Fatalf("%d calls, %q", calls, err)
	}

	// The caller can end the retries: no attempt follows a refusal.
	rec, restore := llm.RecordRetryWaits(1)
	calls = 0
	err = llm.Retry(context.Background(), func(context.Context) error { calls++; return transient(0) }, func() bool { return calls < 2 })
	restore()
	if calls != 2 || len(rec.List()) != 1 || backendError(t, err).Attempts != 2 {
		t.Fatalf("%d calls, waits %v, %v", calls, rec.List(), err)
	}
}

// Task 2.1: a cancel during a wait ends it at once, with the context's
// error, and nothing more is attempted. A deadline that the wait would pass
// ends the loop before the wait, with the failure itself.
func TestRetryWaitIsCancellable(t *testing.T) {
	defer llm.SetRetryJitter(1)()
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	start := time.Now()
	err := llm.Retry(ctx, func(context.Context) error {
		calls++
		time.AfterFunc(30*time.Millisecond, cancel)
		return &llm.Error{Class: llm.Transient, RetryAfter: 10 * time.Second, Err: errors.New("busy")}
	}, nil)
	if err != context.Canceled || calls != 1 {
		t.Fatalf("%v after %d calls", err, calls)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the cancelled wait took %s", elapsed)
	}

	// A context that is already over makes no attempt at all.
	calls = 0
	if err := llm.Retry(ctx, func(context.Context) error { calls++; return nil }, nil); err != context.Canceled || calls != 0 {
		t.Fatalf("%v after %d calls", err, calls)
	}

	// The deadline is nearer than the wait: the failure is returned now.
	ctx, stop := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer stop()
	calls = 0
	start = time.Now()
	err = llm.Retry(ctx, func(context.Context) error {
		calls++
		return &llm.Error{Class: llm.Transient, RetryAfter: 5 * time.Second, Err: errors.New("busy")}
	}, nil)
	if calls != 1 || err == nil || err.Error() != "busy" || time.Since(start) > 300*time.Millisecond {
		t.Fatalf("%v after %d calls and %s", err, calls, time.Since(start))
	}
}

// Task 2.2: the loop in postJSON, against the fake server.
func TestRequestsAreRetried(t *testing.T) {
	rec, restore := llm.RecordRetryWaits(1)
	defer restore()
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 1), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	srv.Key = "sk-right"
	remote := remoteAt(t, srv.URL+"/v1", "sk-right")
	ctx := context.Background()

	// Two 500s and then a success: the caller sees the success only.
	srv.Fail("/v1/models", 2, 500, "")
	names, err := remote.Models(ctx)
	if err != nil || len(names) != 2 || srv.Count("/v1/models") != 3 {
		t.Fatalf("%v %v after %d requests", names, err, srv.Count("/v1/models"))
	}
	if !reflect.DeepEqual(rec.List(), []time.Duration{500 * time.Millisecond, time.Second}) {
		t.Fatalf("waits %v", rec.List())
	}

	// The body is sent whole on every attempt, with the key.
	srv.Fail("/v1/embeddings", 2, 503, "")
	vectors, err := remote.Embedder("embed-test").Embed(ctx, []string{"alpha", "beta"})
	if err != nil || len(vectors) != 2 {
		t.Fatalf("%v", err)
	}
	var bodies []string
	for _, r := range srv.Requests() {
		if r.Path == "/v1/embeddings" {
			bodies = append(bodies, r.Body)
			if r.Auth != "Bearer sk-right" {
				t.Fatalf("authorization %q", r.Auth)
			}
		}
	}
	if len(bodies) != 3 || bodies[0] != bodies[2] || bodies[1] != bodies[2] || !strings.Contains(bodies[0], `"input":["alpha","beta"]`) {
		t.Fatalf("bodies %q", bodies)
	}

	// A 429 with a delay: the wait is the server's.
	before := len(rec.List())
	srv.Fail("/v1/models", 1, 429, "2")
	if _, err := remote.Models(ctx); err != nil {
		t.Fatal(err)
	}
	if waits := rec.List()[before:]; !reflect.DeepEqual(waits, []time.Duration{2 * time.Second}) {
		t.Fatalf("waits %v", waits)
	}
	// ... and as a date.
	before = len(rec.List())
	srv.Fail("/v1/models", 1, 503, time.Now().Add(10*time.Second).UTC().Format(http.TimeFormat))
	if _, err := remote.Models(ctx); err != nil {
		t.Fatal(err)
	}
	if waits := rec.List()[before:]; len(waits) != 1 || waits[0] < 8*time.Second || waits[0] > 10*time.Second {
		t.Fatalf("waits %v", waits)
	}
	// A delay on a response that is not retried is not read.
	srv.Fail("/v1/models", 1, 403, "5")
	_, err = remote.Models(ctx)
	if be := backendError(t, err); be.RetryAfter != 0 || be.Class != llm.Permanent {
		t.Fatalf("%+v", be)
	}

	// A 401 is sent once.
	before, sent := len(rec.List()), srv.Count("/v1/models")
	_, err = remoteAt(t, srv.URL+"/v1", "sk-wrong").Models(ctx)
	be := backendError(t, err)
	if be.Class != llm.Permanent || be.Status != 401 || be.Attempts != 1 || srv.Count("/v1/models") != sent+1 || len(rec.List()) != before {
		t.Fatalf("%+v after %d requests", be, srv.Count("/v1/models")-sent)
	}
	if !strings.HasPrefix(err.Error(), "the backend answered HTTP 401") {
		t.Fatalf("%q", err)
	}

	// The budget ends with the last cause, and says how often it tried.
	sent = srv.Count("/v1/models")
	srv.Fail("/v1/models", 3, 500, "")
	srv.Fail("/v1/models", -1, 503, "")
	_, err = remote.Models(ctx)
	be = backendError(t, err)
	if be.Status != 503 || be.Attempts != 4 || srv.Count("/v1/models") != sent+4 {
		t.Fatalf("%+v after %d requests", be, srv.Count("/v1/models")-sent)
	}
	if err.Error() != "after 4 attempts: the backend answered HTTP 503: injected failure 503" {
		t.Fatalf("%q", err)
	}
	srv.ClearFaults()

	// A delay above the cap: one request, and the delay is in the message.
	sent, before = srv.Count("/v1/models"), len(rec.List())
	srv.Fail("/v1/models", -1, 429, "120")
	_, err = remote.Models(ctx)
	if srv.Count("/v1/models") != sent+1 || len(rec.List()) != before {
		t.Fatalf("%d requests", srv.Count("/v1/models")-sent)
	}
	if be := backendError(t, err); be.RetryAfter != 2*time.Minute || !strings.Contains(err.Error(), "the server asked to wait 120 seconds") {
		t.Fatalf("%q", err)
	}
}

// Task 2.2: a cancel during the wait makes no further request.
func TestCancelDuringTheWaitSendsNothingMore(t *testing.T) {
	defer llm.SetRetryJitter(1)()
	srv := llmtest.NewServer(llmtest.EmbedModel("m"))
	defer srv.Close()
	srv.Fail("/api/tags", -1, 429, "5")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := localAt(t, srv.URL).Models(ctx)
	if err != context.Canceled {
		t.Fatalf("%v (%T)", err, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the cancel took %s", elapsed)
	}
	time.Sleep(150 * time.Millisecond)
	if n := srv.Count("/api/tags"); n != 1 {
		t.Fatalf("%d requests", n)
	}
}

// The scenario "a short delay is waited", with the real clock.
func TestRetryAfterIsReallyWaited(t *testing.T) {
	if testing.Short() {
		t.Skip("waits two seconds")
	}
	srv := llmtest.NewServer(llmtest.EmbedModel("m"))
	defer srv.Close()
	srv.Fail("/api/tags", 1, 429, "2")
	start := time.Now()
	if _, err := localAt(t, srv.URL).Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 2*time.Second || elapsed > 10*time.Second || srv.Count("/api/tags") != 2 {
		t.Fatalf("%s for %d requests", elapsed, srv.Count("/api/tags"))
	}
}

// chats returns the two chat clients against one fake server, with the path
// each one posts to.
func chats(t *testing.T, srv *llmtest.Server) map[string]llm.Chat {
	t.Helper()
	return map[string]llm.Chat{
		"/api/chat":            localAt(t, srv.URL).Chat("qwen-test"),
		"/v1/chat/completions": remoteAt(t, srv.URL+"/v1", srv.Key).Chat("gpt-test"),
	}
}

// Task 3.1: a chat is retried only while no text has been delivered.
func TestChatRetriesOnlyBeforeTheFirstToken(t *testing.T) {
	answer := []string{"one", " two", " three"}
	for _, path := range []string{"/api/chat", "/v1/chat/completions"} {
		t.Run(path, func(t *testing.T) {
			rec, restore := llm.RecordRetryWaits(1)
			defer restore()
			srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 1))
			defer srv.Close()
			srv.Key = "sk-right"
			srv.Answer = func([]llmtest.ChatMessage) []string { return answer }
			chat := chats(t, srv)[path]
			ctx := context.Background()

			// The request is refused twice, then answered.
			srv.Fail(path, 1, 503, "")
			srv.Fail(path, 1, 429, "3")
			tokens, err := collect(t, chat, ctx)
			if err != nil || !reflect.DeepEqual(tokens, answer) || srv.Count(path) != 3 {
				t.Fatalf("%q %v after %d requests", tokens, err, srv.Count(path))
			}
			if !reflect.DeepEqual(rec.List(), []time.Duration{500 * time.Millisecond, 3 * time.Second}) {
				t.Fatalf("waits %v", rec.List())
			}

			// The connection drops before any text, twice: the answer still
			// streams, once.
			sent := srv.Count(path)
			srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = 2, 0 })
			tokens, err = collect(t, chat, ctx)
			if err != nil || !reflect.DeepEqual(tokens, answer) || srv.Count(path) != sent+3 {
				t.Fatalf("%q %v after %d requests", tokens, err, srv.Count(path)-sent)
			}

			// The connection drops after two tokens: they are kept, the
			// failure is returned, and nothing is sent again.
			sent, waits := srv.Count(path), len(rec.List())
			srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = -1, 2 })
			tokens, err = collect(t, chat, ctx)
			be := backendError(t, err)
			if !reflect.DeepEqual(tokens, answer[:2]) || srv.Count(path) != sent+1 || len(rec.List()) != waits {
				t.Fatalf("%q after %d requests and %d waits", tokens, srv.Count(path)-sent, len(rec.List())-waits)
			}
			if be.Class != llm.Transient || be.Attempts != 1 || err.Error() != "the connection closed in the middle of the answer" {
				t.Fatalf("%+v: %q", be, err)
			}

			// A refusal and then a drop after text: one retry, then final.
			sent = srv.Count(path)
			srv.Fail(path, 1, 500, "")
			tokens, err = collect(t, chat, ctx)
			if !reflect.DeepEqual(tokens, answer[:2]) || srv.Count(path) != sent+2 {
				t.Fatalf("%q after %d requests", tokens, srv.Count(path)-sent)
			}
			if err == nil || err.Error() != "after 2 attempts: the connection closed in the middle of the answer" {
				t.Fatalf("%v", err)
			}

			// The request and the stream share one budget: two refusals and
			// two drops before text are four attempts, and no fifth is made.
			sent = srv.Count(path)
			srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = -1, 0 })
			srv.Fail(path, 2, 502, "")
			tokens, err = collect(t, chat, ctx)
			if len(tokens) != 0 || srv.Count(path) != sent+4 {
				t.Fatalf("%q after %d requests", tokens, srv.Count(path)-sent)
			}
			if be := backendError(t, err); be.Attempts != 4 || !strings.HasPrefix(err.Error(), "after 4 attempts: ") {
				t.Fatalf("%q", err)
			}

			// A permanent refusal is made once.
			srv.Set(func(s *llmtest.Server) { s.DropChat = 0 })
			sent = srv.Count(path)
			srv.Fail(path, -1, 401, "")
			tokens, err = collect(t, chat, ctx)
			if be := backendError(t, err); be.Class != llm.Permanent || be.Status != 401 || len(tokens) != 0 || srv.Count(path) != sent+1 {
				t.Fatalf("%+v after %d requests", be, srv.Count(path)-sent)
			}
			srv.ClearFaults()

			// A cancel between attempts is the context's error.
			srv.Fail(path, -1, 503, "")
			cctx, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := collect(t, chat, cctx); err != context.Canceled {
				t.Fatalf("%v", err)
			}
		})
	}
}

// Task 3.1: a wrong key is not retried by the remote chat client.
func TestChatWrongKeyIsSentOnce(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 1))
	defer srv.Close()
	srv.Key = "sk-right"
	tokens, err := collect(t, remoteAt(t, srv.URL+"/v1", "sk-wrong").Chat("gpt-test"), context.Background())
	if be := backendError(t, err); be.Status != 401 || be.Attempts != 1 || len(tokens) != 0 || srv.Count("/v1/chat/completions") != 1 {
		t.Fatalf("%+v after %d requests", be, srv.Count("/v1/chat/completions"))
	}
}

// What the backend says inside a stream is its answer, not a fault of the
// connection: an error event and a broken line are permanent and are not
// asked for again, before or after text.
func TestStreamContentErrorsAreNotRetried(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 1))
	defer srv.Close()
	srv.Key = "sk-secret-value"
	srv.StreamError = true
	_, err := collect(t, remoteAt(t, srv.URL+"/v1", "sk-secret-value").Chat("gpt-test"), context.Background())
	if be := backendError(t, err); be.Class != llm.Permanent || srv.Count("/v1/chat/completions") != 1 {
		t.Fatalf("%+v after %d requests", be, srv.Count("/v1/chat/completions"))
	}
	if strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatalf("%q", err)
	}

	var count atomic.Int32
	raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.NotFound(w, r) // the context window lookup is not a chat request
			return
		}
		count.Add(1)
		io.WriteString(w, "this is not JSON\n")
	}))
	defer raw.Close()
	_, err = collect(t, localAt(t, raw.URL).Chat("m"), context.Background())
	if be := backendError(t, err); be.Class != llm.Permanent || count.Load() != 1 {
		t.Fatalf("%+v after %d requests", be, count.Load())
	}
}

// A backend that sends its headers and then nothing is a timeout, which is
// transient: before any text it is asked again, within the attempts, and
// the final failure is still the stall.
func TestStalledStreamIsRetriedBeforeText(t *testing.T) {
	defer llm.SetIdleTimeout(150 * time.Millisecond)()
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	var count atomic.Int32
	answerAt := int32(0)
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.NotFound(w, r) // the context window lookup is not a chat request
			return
		}
		n := count.Add(1)
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		if n == atomic.LoadInt32(&answerAt) {
			io.WriteString(w, `{"message":{"content":"late"},"done":true}`+"\n")
			return
		}
		<-r.Context().Done()
	}))
	defer stall.Close()
	chat := localAt(t, stall.URL).Chat("m")
	tokens, err := collect(t, chat, context.Background())
	if !errors.Is(err, llm.ErrBackendStalled) || len(tokens) != 0 || int(count.Load()) != llm.RetryAttempts {
		t.Fatalf("%v after %d requests", err, count.Load())
	}
	if be := backendError(t, err); be.Class != llm.Transient || err.Error() != "after 4 attempts: the backend stopped sending data" {
		t.Fatalf("%+v: %q", be, err)
	}

	// The second attempt answers.
	count.Store(0)
	atomic.StoreInt32(&answerAt, 2)
	tokens, err = collect(t, chat, context.Background())
	if err != nil || !reflect.DeepEqual(tokens, []string{"late"}) || count.Load() != 2 {
		t.Fatalf("%q %v after %d requests", tokens, err, count.Load())
	}
}

// Task 5.1: a final failure names its attempts and never holds the key, also
// when the backend quotes the key in every attempt; a success after retries
// is plain.
func TestFinalFailureNamesAttemptsWithoutTheKey(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	const key = "sk-secret-0123456789abcdefghijklmnopqrstuvwxyz"
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 1), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	srv.Key = key
	remote := remoteAt(t, srv.URL+"/v1", key)
	ctx := context.Background()

	quoting := `{"error":{"message":"overloaded while serving Authorization: Bearer ` + key + ` please retry"}}`
	check := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: no error", what)
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "after 4 attempts: the backend answered HTTP 503: overloaded") {
			t.Fatalf("%s: %q", what, msg)
		}
		for n := 6; n <= len(key); n++ {
			if strings.Contains(msg, key[:n]) {
				t.Fatalf("%s: the message holds %d characters of the key: %q", what, n, msg)
			}
		}
		if !strings.Contains(msg, "[API key removed]") {
			t.Fatalf("%s: %q", what, msg)
		}
		var be *llm.Error
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), key) {
				t.Fatalf("%s: a wrapped error holds the key", what)
			}
		}
		if !errors.As(err, &be) || be.Attempts != 4 {
			t.Fatalf("%s: %+v", what, be)
		}
	}
	for _, path := range []string{"/v1/models", "/v1/embeddings", "/v1/chat/completions"} {
		srv.FailWith(path, -1, 503, "", quoting)
	}
	_, err := remote.Models(ctx)
	check("models", err)
	_, err = remote.Embedder("embed-test").Embed(ctx, []string{"text"})
	check("embeddings", err)
	_, err = collect(t, remote.Chat("gpt-test"), ctx)
	check("chat", err)

	// The key is cut at the end of the excerpt in every attempt.
	srv.ClearFaults()
	cut := `{"error":{"message":"` + strings.Repeat("x", 4096-len(`{"error":{"message":"`)-20) + key
	srv.FailWith("/v1/models", -1, 500, "", cut)
	_, err = remote.Models(ctx)
	for n := 6; n <= len(key); n++ {
		if strings.Contains(err.Error(), key[:n]) {
			t.Fatalf("the message holds %d characters of the key", n)
		}
	}
	if !strings.HasPrefix(err.Error(), "after 4 attempts: ") {
		t.Fatalf("%q", err)
	}

	// A retried success says nothing.
	srv.ClearFaults()
	srv.Fail("/v1/embeddings", 3, 500, "")
	if v, err := remote.Embedder("embed-test").Embed(ctx, []string{"text"}); err != nil || len(v) != 1 {
		t.Fatalf("%v", err)
	}
	srv.Fail("/v1/chat/completions", 3, 500, "")
	if tokens, err := collect(t, remote.Chat("gpt-test"), ctx); err != nil || len(tokens) == 0 {
		t.Fatalf("%v", err)
	}
}

// A hostile backend cannot use the retries to hold the caller: whatever it
// answers, the requests and the waiting stay inside the budget.
func TestRetryBudgetHoldsAgainstAHostileBackend(t *testing.T) {
	headers := []string{"", "0", "1", "19", "20", "21", "86400", "-1", "junk", strings.Repeat("9", 40),
		time.Now().Add(15 * time.Second).UTC().Format(http.TimeFormat),
		time.Now().Add(-15 * time.Second).UTC().Format(http.TimeFormat),
		time.Now().AddDate(10, 0, 0).UTC().Format(http.TimeFormat)}
	for _, status := range []int{408, 425, 429, 500, 502, 503, 504} {
		for _, header := range headers {
			for _, jitter := range []float64{0, 0.5, 1} {
				rec, restore := llm.RecordRetryWaits(jitter)
				h := http.Header{}
				if header != "" {
					h.Set("Retry-After", header)
				}
				srv, count := statusServer(t, status, h, strings.Repeat("A", 1<<20))
				_, err := localAt(t, srv.URL).Models(context.Background())
				restore()
				srv.Close()
				if err == nil {
					t.Fatalf("status %d header %q: no error", status, header)
				}
				if n := count.Load(); n < 1 || n > llm.RetryAttempts {
					t.Fatalf("status %d header %q: %d requests", status, header, n)
				}
				if rec.Total() > llm.RetryMaxWait {
					t.Fatalf("status %d header %q: waited %s", status, header, rec.Total())
				}
				for _, d := range rec.List() {
					if d < 0 || d > llm.RetryMaxDelay {
						t.Fatalf("status %d header %q: one wait of %s", status, header, d)
					}
				}
				if len(err.Error()) > 600 {
					t.Fatalf("status %d header %q: a message of %d bytes", status, header, len(err.Error()))
				}
			}
		}
	}
}

// A redirect is still refused, and is not followed on a retry either: the
// key and the passages stay with the configured host.
func TestRedirectIsNotFollowedOnRetry(t *testing.T) {
	_, restore := llm.RecordRetryWaits(1)
	defer restore()
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Fail first, so the redirect arrives on a retried attempt.
		if count.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		http.Redirect(w, r, other.URL+"/v1/embeddings", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	_, err := remoteAt(t, srv.URL+"/v1", "sk-secret-value").Embedder("m").Embed(context.Background(), []string{"private text"})
	be := backendError(t, err)
	if be.Class != llm.Permanent || be.Status != 307 || count.Load() != 2 || elsewhere.Load() != 0 {
		t.Fatalf("%+v: %d requests, %d elsewhere", be, count.Load(), elsewhere.Load())
	}
	if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("%q", err)
	}
}
