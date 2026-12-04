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
 * @file browse.go
 * @package fileserve
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package fileserve

import (
	"html"
	"io/fs"
	"net/url"
	"sort"
	"strings"
)

// BrowseHTML renders the directory listing shared by both servers. Names are
// HTML-escaped and links are escaped per URL segment, so a file called
// "<script>" is shown literally and linked safely.
func BrowseHTML(urlPath, rel string, entries []fs.DirEntry, dotfiles bool) []byte {
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	var b strings.Builder

	b.WriteString("<!doctype html><html><body><h1>Index of ")
	b.WriteString(html.EscapeString(urlPath))
	b.WriteString("</h1><ul>")

	if rel != "." {
		b.WriteString(`<li><a href="../">../</a></li>`)
	}

	for _, entry := range entries {
		name := entry.Name()
		if !dotfiles && strings.HasPrefix(name, ".") {
			continue
		}

		link := url.PathEscape(name)
		label := html.EscapeString(name)
		if entry.IsDir() {
			link += "/"
			label += "/"
		}

		b.WriteString(`<li><a href="`)
		b.WriteString(html.EscapeString(link))
		b.WriteString(`">`)
		b.WriteString(label)
		b.WriteString("</a></li>")
	}

	b.WriteString("</ul></body></html>")

	return []byte(b.String())
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
