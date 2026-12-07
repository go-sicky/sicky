/*
 * The MIT License (MIT)
 *
 * Copyright (c) 2024 HereweTech Co.LTD
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
 * FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
 * COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
 * IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
 * CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
 */

/**
 * @file retry.go
 * @package resilience
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package resilience

import (
	"context"
	"math/rand/v2"
	"time"
)

// RetryPolicy controls Do. MaxAttempts includes the first attempt; values
// below one are treated as one (no retry). Retryable nil retries every error.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Jitter      bool
	Retryable   func(error) bool
}

// Do runs fn until it succeeds, the policy stops retrying, or ctx is done.
// The delay doubles each attempt, capped by MaxDelay; Jitter randomizes it.
func Do(ctx context.Context, policy RetryPolicy, fn func(context.Context) error) error {
	if fn == nil {
		return nil
	}

	attempts := policy.MaxAttempts
	if attempts <= 0 {
		attempts = 1
	}

	var err error

	for attempt := range attempts {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		err = fn(ctx)
		if err == nil {
			return nil
		}

		if policy.Retryable != nil && !policy.Retryable(err) {
			return err
		}

		if attempt == attempts-1 {
			break
		}

		delay := policy.BaseDelay
		if delay > 0 {
			for range attempt {
				delay *= 2
				if policy.MaxDelay > 0 && delay >= policy.MaxDelay {
					delay = policy.MaxDelay

					break
				}
			}
		}

		if policy.Jitter && delay > 0 {
			//nolint:gosec // jitter only spreads retries; it is not a security decision
			delay = time.Duration(rand.Int64N(int64(delay)) + 1)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()

			return ctx.Err()
		case <-timer.C:
		}
	}

	return err
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
