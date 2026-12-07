# Resilience Primitives

`resilience/` contains small, dependency-free building blocks plus opt-in
adapters for the three request/stream protocols the framework ships. The
primitives are not wired into any default server chain and no adapter is
auto-mounted: attach them through the server extension points, so existing
projects keep their behavior.

## Rate limiting

```go
limiter := resilience.NewLimiter(100, 200) // 100/s, burst 200

if !limiter.Allow() {
    return errors.New("rate limited")
}
```

The limiter is process-local. Use Redis or a gateway for a shared limit.

## Circuit breaker

```go
breaker := resilience.NewBreaker(5, 10*time.Second)

if !breaker.Allow() {
    return errors.New("upstream circuit open")
}
err := callUpstream(ctx)
if err != nil {
    breaker.Failure()
} else {
    breaker.Success()
}
```

The breaker allows one half-open probe after the cooldown; a failed probe
reopens it.

## Retry

```go
err := resilience.Do(ctx, resilience.RetryPolicy{
    MaxAttempts: 3,
    BaseDelay:   50 * time.Millisecond,
    MaxDelay:    time.Second,
    Jitter:      true,
    Retryable:   func(err error) bool { return !errors.Is(err, ErrPermanent) },
}, func(ctx context.Context) error {
    return callUpstream(ctx)
})
```

Only retry idempotent operations. `Retryable` nil retries every error.

## Bulkhead

```go
bulkhead := resilience.NewBulkhead(32)

if err := bulkhead.Acquire(ctx); err != nil {
    return err
}
defer bulkhead.Release()
```

`Acquire` blocks until a slot is free or the context ends.

## Server adapters

Every adapter is opt-in: it is a middleware value you mount yourself, and a nil
primitive allows everything, so a missing limiter/breaker/bulkhead disables that
guard instead of failing startup. Mount the guards in front of the handler, in
the order limiter → breaker → bulkhead: the limiter is the cheapest rejection,
the breaker only trips on requests that actually ran, and a bulkhead slot is
held for the whole handler so it belongs closest to the work.

### HTTP (`server/http`)

```go
srv.Use(
    resilience.HTTPLimit(limiter),
    resilience.HTTPBreaker(breaker),
    resilience.HTTPBulkhead(bulkhead),
)
```

`Use` rebuilds the router and re-attaches every handler, and must be called
before `Start`. Rejections are answered by the middleware itself, never by the
error responder, and never echo an internal error:

| primitive | status | body |
| --- | --- | --- |
| `HTTPLimit` | 429 | `{"error":"too many requests"}` |
| `HTTPBreaker` | 503 | `{"error":"service unavailable"}` |
| `HTTPBulkhead` | 503 | `{"error":"service unavailable"}` |

`HTTPBreaker` records `Success` on a nil handler error and `Failure` otherwise,
including a panic (which it re-raises for the server's recovery middleware).

`HTTPRetry` replays the inner chain and only for `GET`/`HEAD`: a request body is
a one-shot reader, so a `POST`/`PUT`/`PATCH` body cannot be rewound and a replay
would send an empty body the second time. Retrying is therefore restricted to
operations whose idempotency the HTTP method already states.

```go
policy := resilience.RetryPolicy{
    MaxAttempts: 3,
    BaseDelay:   50 * time.Millisecond,
    MaxDelay:    time.Second,
    Jitter:      true,
    Retryable:   func(err error) bool { return !errors.Is(err, ErrPermanent) },
}

// Correct mount point: retry runs inside every responder, so it sees the raw
// handler error before anything is written.
router.GET("/items/:id", resilience.HTTPRetry(policy)(getItem))
```

An attempt that starts the response is never replayed - net/http cannot
un-write a status line - and the final error is returned unchanged.
`server/http` installs its error middleware innermost, so a handler mounted via
`srv.Use(resilience.HTTPRetry(...))` has always had its 4xx/5xx written below
the middleware by the time the error arrives: mount retry around the handler
(above) when you expect it to fire.

### Fiber (`server/fiber`)

```go
srv.Use(
    resilience.FiberLimit(limiter),
    resilience.FiberBreaker(breaker),
    resilience.FiberBulkhead(bulkhead),
)
```

`Use` must be called before `Handle`: Fiber matches routes in registration
order, so a middleware mounted after the route is shadowed by it. Rejections
return `fiber.NewError` with the same 429/503 codes and message text, so they
are answered by the app's error handler exactly like any other `fiber.Error`
(the built-in `server/fiber` handler answers the message as `text/plain`).

`FiberRetry` has the same `GET`/`HEAD` restriction and the same
`RetryPolicy`. Fiber keeps a per-request handler cursor and cannot rewind it,
so a replay restarts the matched route chain: every middleware registered
before `FiberRetry` (the stack's access log, tracing and RED metrics included)
runs once per attempt. The handler must fail before writing, because the
per-request response buffer keeps the bytes of every attempt.

### gRPC (`server/grpc`)

```go
srv.Use(
    resilience.UnaryLimit(limiter),
    resilience.UnaryBreaker(breaker),
    resilience.UnaryBulkhead(bulkhead),
)
srv.UseStream(
    resilience.StreamLimit(limiter),
    resilience.StreamBreaker(breaker),
    resilience.StreamBulkhead(bulkhead),
)
```

`Use`/`UseStream` append to the dynamic application chain, which runs after the
built-in recovery, tracing and access-log interceptors. Rejection codes:

| primitive | code |
| --- | --- |
| `UnaryLimit`, `StreamLimit` | `ResourceExhausted` |
| `UnaryBulkhead`, `StreamBulkhead` | `ResourceExhausted` |
| `UnaryBreaker`, `StreamBreaker` | `Unavailable` |

A bulkhead waits for a slot until the RPC context ends, so a saturated bulkhead
turns a client deadline into `ResourceExhausted` rather than queueing forever.
A breaker counts a whole stream as one outcome.

`UnaryRetry` replays the handler only; a response produced by a failed attempt
is never returned, and the final error is unchanged. gRPC method names do not
state idempotency, so the policy is the only gate: set `Retryable` to an error
classification that excludes non-idempotent failures. There is no stream retry
adapter - a stream is not replayable once frames have been sent.

## Invalid or unavailable inputs

All adapters treat a nil primitive as "no guard": `HTTPLimit(nil)` passes every
request through, and the same holds for the breaker and bulkhead on every
protocol. There is no adapter-level configuration validation because a nil
primitive is a supported disabled state, not a misconfiguration.

## Metrics

Every adapter records into two collectors:

- `sicky_resilience_decisions_total{primitive,result}`
- `sicky_resilience_duration_seconds{primitive}`

`primitive` is one of `limit`, `breaker`, `bulkhead`, `retry` and `result` is
one of the values below. Both are fixed sets, so the series count is bounded.

| primitive | results | duration |
| --- | --- | --- |
| `limit` | `allow`, `reject` | decision time |
| `bulkhead` | `allow`, `reject` | acquire time |
| `breaker` | `reject`, `success`, `failure` | decision time for `reject`, guarded call time otherwise |
| `retry` | `retry`, `success`, `failure` | the replayed attempt's time for `retry`, total time otherwise |

`retry` counts extra attempts, not failed attempts: a request that fails three
times with `MaxAttempts: 3` records `retry` twice and `failure` once. Request
routes, gRPC method names and error text never reach a label.
