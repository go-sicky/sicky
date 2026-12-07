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
 * @file dialect.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package cli

// dialectTemplateData carries the Go-source fragments a generated model needs
// for one Bun dialect. The entity templates stay readable instead of embedding
// a five-way switch in every struct tag and query.
//
// Quoted* and OrderFormat values are already escaped for a double-quoted Go
// string literal: the PostgreSQL form carries `\"`, the MySQL form carries
// backticks. A template writes them between the quotes.
type dialectTemplateData struct {
	IDTag            string
	NameTag          string
	CreatedAtTag     string
	UpdatedAtTag     string
	QuotedTable      string
	QuotedName       string
	QuotedID         string
	QuotedCreatedAt  string
	OrderFormat      string
	TableIfNotExists string
	IndexIfNotExists string
}

// dialectTemplate returns the model fragments for dialect. An unknown dialect
// is treated as postgres; callers validate the value before rendering.
func dialectTemplate(dialect, table string) dialectTemplateData {
	// PostgreSQL is the scaffold's default, so it is also the fallback.
	quote := func(identifier string) string { return `\"` + identifier + `\"` }
	tableIfNotExists := ".IfNotExists()"
	indexIfNotExists := ".IfNotExists()"

	data := dialectTemplateData{
		IDTag:        "id,pk,type:uuid",
		NameTag:      "name,notnull,type:text",
		CreatedAtTag: "created_at,notnull,type:timestamptz,default:current_timestamp",
		UpdatedAtTag: "updated_at,notnull,type:timestamptz,default:current_timestamp",
	}

	switch dialect {
	case "mysql":
		quote = func(identifier string) string { return "`" + identifier + "`" }
		indexIfNotExists = ""

		data.IDTag = "id,pk,type:char(36)"
		data.NameTag = "name,notnull,type:varchar(255)"
		data.CreatedAtTag = "created_at,notnull,type:datetime(6),default:current_timestamp(6)"
		data.UpdatedAtTag = "updated_at,notnull,type:datetime(6),default:current_timestamp(6)"
	case "sqlite":
		data.IDTag = "id,pk,type:text"
		data.NameTag = "name,notnull,type:text"
		data.CreatedAtTag = "created_at,notnull,type:datetime,default:current_timestamp"
		data.UpdatedAtTag = "updated_at,notnull,type:datetime,default:current_timestamp"
	case "mssql":
		tableIfNotExists = ""
		indexIfNotExists = ""

		data.IDTag = "id,pk,type:uniqueidentifier"
		data.NameTag = "name,notnull,type:nvarchar(255)"
		data.CreatedAtTag = "created_at,notnull,type:datetime2,default:sysutcdatetime()"
		data.UpdatedAtTag = "updated_at,notnull,type:datetime2,default:sysutcdatetime()"
	case "dameng":
		indexIfNotExists = ""

		data.IDTag = "id,pk,type:varchar(36)"
		data.NameTag = "name,notnull,type:varchar(255)"
		data.CreatedAtTag = "created_at,notnull,type:timestamp,default:current_timestamp"
		data.UpdatedAtTag = "updated_at,notnull,type:timestamp,default:current_timestamp"
	}

	data.TableIfNotExists = tableIfNotExists
	data.IndexIfNotExists = indexIfNotExists
	data.QuotedTable = quote(table)
	data.QuotedName = quote(table) + "." + quote("name")
	data.QuotedID = quote(table) + "." + quote("id")
	data.QuotedCreatedAt = quote(table) + "." + quote("created_at")
	data.OrderFormat = quote(table) + "." + quote("%s") + " %s"

	return data
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
