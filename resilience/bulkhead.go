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
 * @file bulkhead.go
 * @package resilience
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package resilience

import "context"

// Bulkhead bounds concurrent work. Acquire blocks until a slot is available
// or ctx is done; Release returns a slot.
type Bulkhead struct {
	sem chan struct{}
}

// NewBulkhead creates a bulkhead with size slots. A non-positive size is
// treated as one.
func NewBulkhead(size int) *Bulkhead {
	if size <= 0 {
		size = 1
	}

	return &Bulkhead{sem: make(chan struct{}, size)}
}

// Acquire takes one slot.
func (b *Bulkhead) Acquire(ctx context.Context) error {
	if b == nil {
		return nil
	}

	select {
	case b.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release returns one slot. It is safe to call after a failed Acquire.
func (b *Bulkhead) Release() {
	if b == nil {
		return
	}

	select {
	case <-b.sem:
	default:
	}
}

// Len reports the number of slots currently held.
func (b *Bulkhead) Len() int {
	if b == nil {
		return 0
	}

	return len(b.sem)
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
