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
 * @file misc.go
 * @package utils
 * @author Dr.NP <np@herewe.tech>
 * @since 11/29/2023
 */

package utils

import (
	"bytes"
	"crypto/md5" //nolint:gosec // G501: MD5String is a non-cryptographic helper (checksums/ETags); never used for auth/secrets in-tree
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"strconv"

	// For submodule upgrade.
	_ "google.golang.org/genproto/protobuf/api"
)

const letterBytes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// RandomString is a utility helper.
func RandomString(length int) string {
	if length <= 0 {
		return ""
	}

	// Rejection-sample uniformly without per-byte big.Int allocs.
	ceiling := 256 - (256 % len(letterBytes))
	b := make([]byte, 0, length)
	raw := make([]byte, length*2)
	for len(b) < length {
		if _, err := crand.Read(raw); err != nil {
			// crypto/rand must never silently degrade; fail fast.
			panic("crypto/rand unavailable: " + err.Error())
		}

		for _, v := range raw {
			if int(v) >= ceiling {
				continue
			}

			b = append(b, letterBytes[int(v)%len(letterBytes)])
			if len(b) == length {
				break
			}
		}
	}

	return string(b)
}

// RandomHex is a utility helper.
func RandomHex(length int) []byte {
	if length <= 0 {
		return nil
	}

	b := make([]byte, length)
	if _, err := crand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}

	return b
}

// MD5String is a utility helper for non-security checksums (ETags, cache
// keys). Do not use it for passwords, tokens, or integrity of untrusted
// data — use sha256.
//
//nolint:gosec // G401: non-cryptographic use by documented contract
func MD5String(input string) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(input)))
}

// GoroutineID is a utility helper.
func GoroutineID() uint64 {
	b := make([]byte, 64)
	b = b[:runtime.Stack(b, false)]
	b = bytes.TrimPrefix(b, []byte("goroutine "))
	b = b[:bytes.IndexByte(b, ' ')]
	n, _ := strconv.ParseUint(string(b), 10, 64)

	return n
}

// SHA256Digest is a utility helper for a salted SHA-256 digest of two
// strings, suitable for cache keys and change detection.
//
// NOT for passwords. There is no work factor and no memory hardness, so a
// leaked table cracks at billions of guesses per second on a GPU and a
// six-digit PIN falls in seconds. Store passwords with bcrypt, scrypt or
// argon2id.
//
// The two arguments are joined with a "@@" separator, which is ambiguous:
// ("a@@b", "c") and ("a", "b@@c") produce the same digest. Pass values that
// cannot contain the separator.
//
// Deprecated: the name promised password hashing, which this does not do.
// Use SHA256Digest, or a real password KDF for passwords.
func SHA256Digest(original, salt string) string {
	h := sha256.New()
	h.Write([]byte(original + "@@" + salt))

	return hex.EncodeToString(h.Sum(nil))
}

// CryptoPassword is a utility helper.
//
// Deprecated: use SHA256Digest. Kept as an alias so existing callers keep
// compiling; see SHA256Digest for why this must not be used for passwords.
func CryptoPassword(original, salt string) string {
	return SHA256Digest(original, salt)
}

// EnsureStatus is a utility helper.
func EnsureStatus(status, bit int64) bool {
	if bit < 0 || bit > 63 {
		return false
	}

	return (status & (1 << bit)) != 0
}

// Order is one sort key of a list query.
//
// Column is matched against an allowlist by the caller that builds the
// query and is never concatenated into SQL: a client-supplied column name
// is an injection point. Desc selects DESC instead of the ASC default.
type Order struct {
	Column string
	Desc   bool
}

// Database query, list filter.
type ListFilter struct {
	Offset int64
	Limit  int64

	// Order holds typed sort keys. Populate it from an allowlist of
	// sortable columns; a model consults it before OrderExprs.
	Order []Order

	// OrderExprs holds raw SQL ORDER BY expressions, consulted only when
	// Order is empty.
	//
	// Deprecated: raw SQL. Anything a caller can influence must not reach
	// an expression string; use Order with an allowlist instead. Kept so
	// existing callers keep compiling and ordering.
	OrderExprs []string
}

func (f *ListFilter) Validate() {
	if f.Offset < 0 {
		f.Offset = 0
	}

	if f.Limit < 0 {
		f.Limit = 10
	}
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
