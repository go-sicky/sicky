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
 * @file etag.go
 * @package fileserve
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package fileserve

import (
	"io/fs"
	"strconv"
	"strings"
)

// ETag builds the weak validator both servers expose for a static file.
func ETag(info fs.FileInfo) string {
	return `W/"` + strconv.FormatInt(info.Size(), 10) + "-" +
		strconv.FormatInt(info.ModTime().UnixNano(), 10) + `"`
}

// ETagMatches reports whether an If-None-Match header matches etag. Weak
// comparison is the right one for a file validator, and "*" matches any
// existing representation.
func ETagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}

	for candidate := range strings.SplitSeq(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}

		if trimWeak(candidate) == trimWeak(etag) {
			return true
		}
	}

	return false
}

func trimWeak(value string) string {
	return strings.TrimPrefix(strings.TrimSpace(value), "W/")
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
