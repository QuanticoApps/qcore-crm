package records

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/fastcrm/qcore/internal/rstore"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
	maxPage         = 1_000_000_000
)

// QueryRequest is one page of a list: searched, filtered, sorted and counted.
type QueryRequest struct {
	Search       string
	Filters      []Filter // all must hold
	On           string   // keeps the rows linked to this id, through a link field or one of OnLists
	OnLists      []string // lists of ids kept beside the fields, for On
	SearchFields []string // default name, else all declared text fields
	SortBy       string   // default created_at; a link sorts by the linked row's name
	SortDir      string   // asc or desc; default desc. Empty values come last either way.
	Zone         string   // whose days a datetime is filtered and sorted by; default UTC
	Page         int      // from 1
	PageSize     int      // default 20, max 100
	HideArchived bool
}

// QueryPage describes the page returned by a list query.
type QueryPage struct {
	Total      *int `json:"total,omitempty"`
	Page       *int `json:"page,omitempty"`
	PageSize   *int `json:"page_size,omitempty"`
	TotalPages *int `json:"total_pages,omitempty"`
}

type QueryResult struct {
	Records []Record `json:"records"`
	*QueryPage
}

const queryTimeout = 5 * time.Second

// Query runs a record query. Errors are safe to show the caller.
func (s *Service) Query(ctx context.Context, entity string, request QueryRequest) (QueryResult, error) {
	table, err := rstore.TableName(entity)
	if err != nil {
		return QueryResult{}, err
	}
	size := request.PageSize
	if size <= 0 {
		size = defaultPageSize
	}
	size = min(size, maxPageSize)
	page := min(max(request.Page, 1), maxPage)

	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	records := []Record{}
	total := 0
	err = s.store.View(ctx, func(tx *sql.Tx) error {
		where, args, order, err := listClauses(ctx, tx, entity, request)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+table+`"`+where, args...).Scan(&total)
		if isMissingTable(err) {
			return nil // nothing written yet
		}
		if err != nil {
			return err
		}
		rows, err := scanRows(ctx, tx, `SELECT * FROM "`+table+`"`+where+order+` LIMIT ? OFFSET ?`,
			append(args, size, (page-1)*size))
		if err != nil {
			return err
		}
		for _, row := range rows {
			record, err := recordFromRow(ctx, tx, entity, row)
			if err != nil {
				return err
			}
			records = append(records, record)
		}
		return nil
	})
	if err != nil {
		return QueryResult{}, err
	}
	pages := (total + size - 1) / size
	return QueryResult{Records: records, QueryPage: &QueryPage{Total: &total, Page: &page, PageSize: &size, TotalPages: &pages}}, nil
}

// listClauses builds the WHERE and ORDER BY text for a list query.
func listClauses(ctx context.Context, tx *sql.Tx, entity string, request QueryRequest) (string, []any, string, error) {
	if _, ok := Zone(request.Zone); !ok {
		return "", nil, "", fmt.Errorf("unknown time zone %q", request.Zone)
	}
	schema, _, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return "", nil, "", err
	}
	indexed, err := indexedFields(ctx, tx, entity)
	if err != nil {
		return "", nil, "", err
	}
	resolve := columnResolver(schema, indexed)

	var parts []string
	var args []any
	if request.Search != "" {
		searchFields := request.SearchFields
		if len(searchFields) == 0 {
			searchFields = defaultSearchFields(schema)
		}
		if len(searchFields) == 0 {
			return "", nil, "", fmt.Errorf("search on %s needs search_fields: it declares no text fields", entity)
		}
		var matches []string
		for _, field := range searchFields {
			column, err := resolve(field)
			if err != nil {
				return "", nil, "", err
			}
			matches = append(matches, column.expr+" LIKE ?")
			args = append(args, "%"+request.Search+"%")
		}
		parts = append(parts, "("+strings.Join(matches, " OR ")+")")
	}
	for _, filter := range request.Filters {
		column, err := resolve(filter.Field)
		if err != nil {
			return "", nil, "", err
		}
		clause, values, err := filter.clause(column, request.Zone)
		if err != nil {
			return "", nil, "", err
		}
		parts = append(parts, clause)
		args = append(args, values...)
	}
	if request.On != "" {
		matches := []string{"0"} // nothing links: no rows
		for name, spec := range schema.Fields {
			if spec.Type != "link" {
				continue
			}
			column, err := resolve(name)
			if err != nil {
				return "", nil, "", err
			}
			matches = append(matches, column.expr+" = ?")
			args = append(args, request.On)
		}
		for _, list := range request.OnLists {
			matches = append(matches, "EXISTS (SELECT 1 FROM json_each(_extra, '$."+list+"') WHERE value = ?)")
			args = append(args, request.On)
		}
		parts = append(parts, "("+strings.Join(matches, " OR ")+")")
	}
	if request.HideArchived {
		expr := `json_extract(_extra, '$.archived_at')`
		if _, declared := schema.Fields["archived_at"]; declared {
			column, err := resolve("archived_at")
			if err != nil {
				return "", nil, "", err
			}
			expr = column.expr
		}
		parts = append(parts, "COALESCE("+expr+", '') = ''")
	}
	where := ""
	if len(parts) > 0 {
		where = " WHERE " + strings.Join(parts, " AND ")
	}

	sortBy := request.SortBy
	if sortBy == "" {
		sortBy = FieldCreatedAt
	}
	column, err := resolve(sortBy)
	if err != nil {
		return "", nil, "", err
	}
	if column.kind == "link" {
		// Links sort by the name shown for the linked row, not its id.
		if column.expr, err = linkedNameExpr(ctx, tx, entity, schema, indexed, sortBy); err != nil {
			return "", nil, "", err
		}
	}
	direction := strings.ToUpper(request.SortDir)
	if direction == "" {
		direction = "DESC"
	}
	if direction != "ASC" && direction != "DESC" {
		return "", nil, "", fmt.Errorf("sort_dir must be asc or desc")
	}
	expr := column.expr
	if expr == FieldCreatedAt || expr == FieldUpdatedAt {
		// Stored stamps trim trailing zeros; dropping the Z keeps text order true.
		expr = "rtrim(" + expr + ", 'Z')"
	}
	if column.kind == "datetime" {
		expr = "qcore_moment(" + expr + ", '" + request.Zone + "')"
	}
	return where, args, " ORDER BY " + orderBy(expr, column.kind, direction) + ", id ASC", nil
}

// orderBy sorts numbers as numbers and text whatever its capitals, with
// empty values last in both directions. A tick box never ticked is unticked.
func orderBy(expr, kind, direction string) string {
	switch kind {
	case "bool":
		return "COALESCE(" + expr + ", 0) " + direction
	case "int", "number", "float", "currency":
		return "(" + expr + " IS NULL) ASC, " + expr + " " + direction
	}
	return "(COALESCE(" + expr + ", '') = '') ASC, " + expr + " COLLATE NOCASE " + direction
}

// linkedNameExpr reads, for each row, the name of the row its link field
// points at: the same name lists show for it (name, else first and last
// name, subject, title, email, id). Every name in it comes from a schema.
func linkedNameExpr(ctx context.Context, tx *sql.Tx, entity string, schema EntitySchema, indexed []string, field string) (string, error) {
	table, err := rstore.TableName(entity)
	if err != nil {
		return "", err
	}
	link, err := columnsOf(schema, indexed, `"`+table+`".`)(field)
	if err != nil {
		return "", err
	}
	spec, declared := schema.Fields[field]
	if !declared {
		spec = schema.Fields[snakeCase(field)]
	}
	targetTable, err := rstore.TableName(spec.LinkEntity)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM "`+targetTable+`" LIMIT 0`); isMissingTable(err) {
		return "NULL", nil // nothing to link to yet
	} else if err != nil {
		return "", err
	}
	target, _, err := loadSchemaInTransaction(ctx, tx, spec.LinkEntity)
	if err != nil {
		return "", err
	}
	targetIndexed, err := indexedFields(ctx, tx, spec.LinkEntity)
	if err != nil {
		return "", err
	}
	resolve := columnsOf(target, targetIndexed, "sort_link.")
	read := func(name string) string {
		if _, ok := target.Fields[name]; !ok {
			return "''"
		}
		column, err := resolve(name)
		if err != nil {
			return "''"
		}
		return "COALESCE(" + column.expr + ", '')"
	}
	names := []string{
		"NULLIF(" + read("name") + ", '')",
		"NULLIF(TRIM(" + read("first_name") + " || ' ' || " + read("last_name") + "), '')",
		"NULLIF(" + read("subject") + ", '')", "NULLIF(" + read("title") + ", '')", "NULLIF(" + read("email") + ", '')",
		"sort_link.id",
	}
	return `(SELECT COALESCE(` + strings.Join(names, ", ") + `) FROM "` + targetTable + `" AS sort_link WHERE sort_link.id = ` + link.expr + `)`, nil
}

// columnResolver is the allow-list of names a query may read: universal
// columns, declared fields, lookup display names and indexed fields.
func columnResolver(schema EntitySchema, indexed []string) func(string) (queryColumn, error) {
	return columnsOf(schema, indexed, "")
}

// columnsOf is columnResolver with every column read from the table that
// qualifier names, such as `"tasks".`, for a query over two tables.
func columnsOf(schema EntitySchema, indexed []string, qualifier string) func(string) (queryColumn, error) {
	columns := map[string]queryColumn{
		"id": {qualifier + "id", "string"}, "version": {qualifier + "version", "int"},
	}
	for _, audit := range auditColumns {
		columns[audit] = queryColumn{qualifier + audit, "string"}
	}
	// A field declared before its column is filled keeps older values in
	// the overflow copy, so declared fields read both places. Names are
	// validated as identifiers when schemas and indexes are registered.
	add := func(name, column, kind string) {
		if _, taken := columns[name]; !taken {
			columns[name] = queryColumn{`COALESCE(` + qualifier + `"` + column + `", json_extract(` + qualifier + `_extra, '$.` + name + `'))`, kind}
		}
	}
	for name, spec := range schema.Fields {
		add(name, "f_"+name, spec.Type)
		if spec.Type == "link" {
			add(linkNameField(name), "f_"+linkNameField(name), "string")
		}
	}
	for _, name := range indexed {
		if _, taken := columns[name]; !taken {
			columns[name] = queryColumn{`json_extract(` + qualifier + `_extra, '$.` + name + `')`, ""}
		}
	}
	aliases := map[string]string{
		"modified_at": FieldUpdatedAt, "modified_by": FieldUpdatedBy,
		"modified_by_id": FieldUpdatedBy, "created_by_id": FieldCreatedBy,
		// Common other spellings of the built-in field names.
		"email_address": "email", "phone_number": "phone",
	}
	return func(name string) (queryColumn, error) {
		for _, candidate := range []string{name, snakeCase(name), aliases[snakeCase(name)]} {
			if column, ok := columns[candidate]; ok {
				return column, nil
			}
		}
		return queryColumn{}, fmt.Errorf("unknown field %q", name)
	}
}

func defaultSearchFields(schema EntitySchema) []string {
	if _, ok := schema.Fields["name"]; ok {
		return []string{"name"}
	}
	var fields []string
	for name, spec := range schema.Fields {
		switch spec.Type {
		case "string", "varchar", "text", "email", "phone", "url":
			fields = append(fields, name)
		}
	}
	slices.Sort(fields)
	return fields
}

// snakeCase accepts camelCase spellings (accountId -> account_id).
func snakeCase(name string) string {
	var out strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) {
			if i > 0 {
				out.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		out.WriteRune(r)
	}
	return out.String()
}
