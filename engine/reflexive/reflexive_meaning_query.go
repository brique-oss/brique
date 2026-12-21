/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package reflexive

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
)

// The default and the bound of limit are those the descriptor capacity/meaning.query.json states.
const (
	defaultMeaningQueryLimit = 50
	maxMeaningQueryLimit     = 1000
	// SQLite stores projected numbers as binary64. Keep integers within its safe range.
	maxMeaningNumber = float64(1<<53 - 1)
)

type meaningQueryFilter struct {
	path     string
	operator string
	text     []string
	number   float64
	matchAll bool
	negated  bool
	// EXISTS with keys: the logical path of each requested key (path.key) resolved to its indexed variants.
	keyPaths [][]string
}

// capSQLiteMeaningQuery implements engine/reflexive/capacity/meaning.query.json.
func (l *ReflexiveLoop) capSQLiteMeaningQuery(msg circulation.Message) {
	in := msg.Intention
	if !l.mustBeRootOrRefuse(in) {
		return
	}

	params := in.Params
	invalid := func(reason, message string) {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: reason}, message))
	}
	var filters []meaningQueryFilter
	if raw, supplied := params[circulation.KeyFilters]; supplied {
		items, ok := raw.([]any)
		if !ok {
			invalid("invalid_filters", "filters must be an array")
			return
		}
		for index, item := range items {
			filter, err := parseMeaningQueryFilter(item)
			if err != nil {
				l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid, map[string]any{
					circulation.KeyReason: "invalid_filter",
					"filter_index":        index,
				}, err.Error()))
				return
			}
			filters = append(filters, filter)
		}
	}

	order, _ := params[circulation.KeyOrderBy].(string)
	order = strings.ToLower(strings.TrimSpace(order))
	orderPath, hasOrderPath := params["order_path"]
	orderDirection, hasOrderDirection := params["order_direction"]
	scope := l.externalReadScope(in)
	from := "elements e"
	orderSQL := "e.name ASC, e.ctx_id ASC, e.element_type ASC"
	var where string
	var args []any
	switch order {
	case "number":
		path, ok := orderPath.(string)
		path = strings.TrimSpace(path)
		if !ok || !meaningScalarPath(path) {
			invalid("invalid_order", "order_path must be a scalar semantic path")
			return
		}
		direction := "ASC"
		if hasOrderDirection {
			switch orderDirection {
			case "asc":
			case "desc":
				direction = "DESC"
			default:
				invalid("invalid_order", "order_direction must be asc or desc")
				return
			}
		}
		from = "kv ranked INDEXED BY idx_kv_key_num JOIN elements e ON e.row_id = ranked.element_row"
		where = " AND ranked.key_path_id = (SELECT path_id FROM paths WHERE path_kind = 'key' AND path_text = ?)" +
			" AND ranked.vtype = 'num' AND ranked.v_num BETWEEN ? AND ?"
		args = append(args, path, -maxMeaningNumber, maxMeaningNumber)
		orderSQL = "ranked.v_num " + direction + ", e.ctx_id ASC, e.element_type ASC, e.name ASC"
	case "", "name", "kind":
		if hasOrderPath || hasOrderDirection {
			invalid("invalid_order", "order_path and order_direction require order_by number")
			return
		}
		if scope != nil {
			from = "elements e INDEXED BY uq_elements_ctx_type_name"
			orderSQL = "e.ctx_id ASC, e.element_type ASC, e.name ASC"
		} else if order == "kind" {
			orderSQL = "e.element_type ASC, e.name ASC, e.ctx_id ASC"
		}
	default:
		invalid("invalid_order", "order_by must be name, kind or number")
		return
	}
	if raw, supplied := params[circulation.KeyOrderBy]; supplied {
		if _, ok := raw.(string); !ok {
			invalid("invalid_order", "order_by must be a string")
			return
		}
	}

	limit, offset := defaultMeaningQueryLimit, 0
	if value, ok := anyToInt(params[circulation.KeyLimit]); ok && value > 0 {
		limit = min(value, maxMeaningQueryLimit)
	}
	if value, ok := anyToInt(params[circulation.KeyOffset]); ok && value >= 0 {
		offset = value
	}

	db, err := l.projection()
	if err != nil {
		detail := err.Error()
		if scope != nil {
			detail = "meaning projection unavailable"
		}
		l.emitResponseError(errorResp(in, circulation.ValueCodeUnavailable,
			map[string]any{circulation.KeyReason: "db_open_failed"}, detail))
		return
	}

	var query strings.Builder
	query.WriteString("SELECT e.element_id, e.ctx_id, e.element_type, e.name FROM ")
	query.WriteString(from)
	query.WriteString(" WHERE 1=1")
	query.WriteString(where)
	if kind, _ := params[circulation.KeyElementKind].(string); strings.TrimSpace(kind) != "" {
		query.WriteString(" AND e.element_type = ?")
		args = append(args, strings.ToLower(strings.TrimSpace(kind)))
	}
	if ctx, _ := params[circulation.KeyCtxId].(string); strings.TrimSpace(ctx) != "" {
		ctx = strings.TrimSpace(ctx)
		if mode, _ := params[circulation.KeyCtxMode].(string); strings.TrimSpace(mode) == circulation.ValueCtxModeSubtree {
			query.WriteString(" AND (e.ctx_id = ? OR (e.ctx_id >= ? AND e.ctx_id < ?))")
			args = append(args, ctx, ctx+"/", ctx+"0")
		} else {
			query.WriteString(" AND e.ctx_id = ?")
			args = append(args, ctx)
		}
	}
	if scope != nil {
		clause, clauseArgs, empty := intervalClause(scope)
		if empty {
			l.emitResponseOK(in, map[string]any{circulation.KeyResult: []map[string]any(nil)})
			return
		}
		query.WriteString(clause)
		args = append(args, clauseArgs...)
	}

	paths := map[string][]string{}
	for _, filter := range filters {
		var variants []string
		if filter.operator == circulation.ValueOpEXISTS && len(filter.text) > 0 {
			filter.keyPaths = make([][]string, len(filter.text))
			for index, key := range filter.text {
				child := filter.path + "." + key
				variants := paths[child]
				if variants == nil {
					variants, err = meaningQueryPathVariants(db, child)
					if err != nil {
						l.meaningQueryFailed(in, scope != nil, err)
						return
					}
					paths[child] = variants
				}
				filter.keyPaths[index] = variants
			}
		} else if filter.operator == circulation.ValueOpEXISTS || len(filter.text) > 0 {
			variants = paths[filter.path]
			if variants == nil {
				variants, err = meaningQueryPathVariants(db, filter.path)
				if err != nil {
					l.meaningQueryFailed(in, scope != nil, err)
					return
				}
				paths[filter.path] = variants
			}
		}
		args = filter.appendSQL(&query, args, variants)
	}
	query.WriteString(" ORDER BY ")
	query.WriteString(orderSQL)
	if scope != nil {
		l.runScopedMeaningQuery(in, db, query.String(), args, scope, limit, offset)
		return
	}

	query.WriteString(" LIMIT ? OFFSET ?")
	rows, err := db.Query(query.String(), append(args, limit, offset)...)
	if err != nil {
		l.meaningQueryFailed(in, false, err)
		return
	}
	defer rows.Close()

	var result []map[string]any
	for rows.Next() {
		var id, ctx, kind, name string
		if err := rows.Scan(&id, &ctx, &kind, &name); err != nil {
			l.meaningQueryFailed(in, false, err)
			return
		}
		result = append(result, map[string]any{
			"element_id": id, "ctx_id": ctx, "element_type": kind, "name": name,
		})
	}
	if err := rows.Err(); err != nil {
		l.meaningQueryFailed(in, false, err)
		return
	}
	l.emitResponseOK(in, map[string]any{circulation.KeyResult: result})
}

func (l *ReflexiveLoop) meaningQueryFailed(in circulation.Intention, scoped bool, err error) {
	message := "query failed"
	if !scoped {
		message = err.Error()
	}
	l.emitResponseError(errorResp(in, circulation.ValueCodeUnavailable,
		map[string]any{circulation.KeyReason: "query_failed"}, message))
}

func parseMeaningQueryFilter(item any) (meaningQueryFilter, error) {
	var filter meaningQueryFilter
	input, ok := item.(map[string]any)
	if !ok {
		return filter, fmt.Errorf("filter must be an object")
	}
	path, _ := input[circulation.KeyPath].(string)
	filter.path = strings.TrimSpace(path)
	if filter.path == "" {
		return filter, fmt.Errorf("path must be a nonempty string")
	}
	if raw, supplied := input["not"]; supplied {
		filter.negated, ok = raw.(bool)
		if !ok {
			return filter, fmt.Errorf("not must be a boolean")
		}
	}
	if raw, supplied := input[circulation.KeyMatch]; supplied {
		match, ok := raw.(string)
		if !ok {
			return filter, fmt.Errorf("match must be ANY or ALL")
		}
		switch strings.ToUpper(strings.TrimSpace(match)) {
		case circulation.ValueMatchAny:
		case circulation.ValueMatchAll:
			filter.matchAll = true
		default:
			return filter, fmt.Errorf("match must be ANY or ALL")
		}
	}
	op, _ := input[circulation.KeyOp].(string)
	op = strings.ToUpper(strings.TrimSpace(op))
	value := input[circulation.KeyValue]
	switch op {
	case circulation.ValueOpEXISTS:
		// Without value: presence of the path. With keys: presence of path.key for them (ANY or ALL).
		filter.operator = op
		if value == nil {
			return filter, nil
		}
		fallthrough
	case circulation.ValueOpLIKE, circulation.ValueOpEQ:
		switch texts := value.(type) {
		case string:
			filter.text = []string{texts}
		case []string:
			filter.text = append([]string(nil), texts...)
		case []any:
			for _, entry := range texts {
				text, ok := entry.(string)
				if !ok {
					return filter, fmt.Errorf("text filter lists must contain only strings")
				}
				filter.text = append(filter.text, text)
			}
		default:
			if op == circulation.ValueOpEQ {
				return filter.withNumber("=", value)
			}
			return filter, fmt.Errorf("%s requires a string or a nonempty array of strings", op)
		}
		if len(filter.text) == 0 {
			return filter, fmt.Errorf("text filter lists must not be empty")
		}
		for index, text := range filter.text {
			filter.text[index] = strings.TrimSpace(text)
			if filter.text[index] == "" {
				return filter, fmt.Errorf("text filter values must not be blank")
			}
			// A key is one segment of the path under filter.path: no dot, and not the array marker.
			if op == circulation.ValueOpEXISTS && (strings.Contains(filter.text[index], ".") || filter.text[index] == "[]") {
				return filter, fmt.Errorf("EXISTS values are keys: one path segment, without a dot")
			}
		}
		filter.operator = op
		return filter, nil
	case "LT":
		return filter.withNumber("<", value)
	case "LTE":
		return filter.withNumber("<=", value)
	case "GT":
		return filter.withNumber(">", value)
	case "GTE":
		return filter.withNumber(">=", value)
	default:
		return filter, fmt.Errorf("op must be EQ, LIKE, EXISTS, LT, LTE, GT or GTE")
	}
}

func meaningScalarPath(path string) bool {
	for _, part := range strings.Split(path, ".") {
		if strings.TrimSpace(part) == "" || part == "[]" {
			return false
		}
	}
	return true
}

func (filter meaningQueryFilter) withNumber(operator string, value any) (meaningQueryFilter, error) {
	if !meaningScalarPath(filter.path) {
		return filter, fmt.Errorf("numeric filters require a scalar semantic path")
	}
	var number float64
	switch typed := value.(type) {
	case json.Number:
		var err error
		number, err = typed.Float64()
		if err != nil {
			return filter, fmt.Errorf("invalid numeric filter value")
		}
	case float64:
		number = typed
	case float32:
		number = float64(typed)
	case int:
		number = float64(typed)
	case int64:
		number = float64(typed)
	default:
		return filter, fmt.Errorf("filter requires a single JSON number or, for EQ, text")
	}
	if !(number >= -maxMeaningNumber && number <= maxMeaningNumber) {
		return filter, fmt.Errorf("numeric filter value exceeds the supported range")
	}
	filter.operator = operator
	filter.number = number
	return filter, nil
}

// An array segment is projected as ".[]". Resolve all indexed variants of a
// logical text or presence path without fanning out the result rows.
func meaningQueryPathVariants(db *sql.DB, path string) ([]string, error) {
	rows, err := db.Query(`SELECT path_text FROM paths
		WHERE path_kind = 'key' AND REPLACE(path_text, '.[]', '') = ? AND path_text != ?`, path, path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	variants := []string{path}
	for rows.Next() {
		var variant string
		if err := rows.Scan(&variant); err != nil {
			return nil, err
		}
		variants = append(variants, variant)
	}
	return variants, rows.Err()
}

func (filter meaningQueryFilter) appendSQL(query *strings.Builder, args []any, paths []string) []any {
	query.WriteString(" AND ")
	if filter.negated {
		query.WriteString("NOT ")
	}
	query.WriteByte('(')
	const predicate = "e.row_id IN (SELECT k.element_row FROM kv k JOIN paths p ON p.path_id = k.key_path_id WHERE p.path_kind = 'key'"
	if filter.operator == circulation.ValueOpEXISTS && len(filter.keyPaths) > 0 {
		// ANY: one presence test over the paths of all keys; ALL: one presence test per key.
		groups := filter.keyPaths
		if !filter.matchAll {
			var all []string
			for _, group := range groups {
				all = append(all, group...)
			}
			groups = [][]string{all}
		}
		for index, group := range groups {
			if index > 0 {
				query.WriteString(" AND ")
			}
			query.WriteString(predicate + " AND p.path_text IN (" + strings.Repeat("?,", len(group)-1) + "?))")
			for _, path := range group {
				args = append(args, path)
			}
		}
		query.WriteByte(')')
		return args
	}
	if len(paths) == 0 {
		query.WriteString(predicate + " AND p.path_text = ? AND k.vtype = 'num' AND k.v_num BETWEEN ? AND ? AND k.v_num ")
		query.WriteString(filter.operator)
		query.WriteString(" ?))")
		return append(args, filter.path, -maxMeaningNumber, maxMeaningNumber, filter.number)
	}

	// For ALL, each requested value needs its own match on the logical path.
	values := [][]string{filter.text}
	if filter.matchAll && len(filter.text) > 1 {
		values = make([][]string, len(filter.text))
		for index := range filter.text {
			values[index] = filter.text[index : index+1]
		}
	}
	for index, texts := range values {
		if index > 0 {
			query.WriteString(" AND ")
		}
		query.WriteString(predicate + " AND p.path_text IN (" + strings.Repeat("?,", len(paths)-1) + "?)")
		for _, path := range paths {
			args = append(args, path)
		}
		switch filter.operator {
		case circulation.ValueOpEQ:
			query.WriteString(" AND k.vtype = 'text' AND k.v_text IN (" + strings.Repeat("?,", len(texts)-1) + "?)")
		case circulation.ValueOpLIKE:
			query.WriteString(" AND k.vtype = 'text' AND (" + strings.Repeat("k.v_text LIKE ? OR ", len(texts)-1) + "k.v_text LIKE ?)")
		}
		for _, value := range texts {
			args = append(args, value)
		}
		query.WriteByte(')')
	}
	query.WriteByte(')')
	return args
}
