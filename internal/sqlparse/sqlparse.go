package sqlparse

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// ParsedQuery represents a parsed SQL SELECT statement.
type ParsedQuery struct {
	Columns       []Column   // SELECT columns
	Filter        string     // WHERE → Datadog filter query
	GroupBy       []string   // GROUP BY fields
	Limit         int        // LIMIT value (0 = use default)
	OrderBy       []OrderKey // ORDER BY keys, in order
	HavingOp      string     // HAVING operator: ">", ">=", "<", "<=", "="
	HavingValue   float64    // HAVING threshold value
	DateTruncUnit string     // DATE_TRUNC unit: "minute", "hour", "day" (empty if not used)
	Notes         []string   // what the user should know about the translation
}

// OrderKey is one ORDER BY key: an aggregate, a field or an alias.
type OrderKey struct {
	Column Column
	Order  string // "desc" (the default, unlike standard SQL) or "asc"
}

// Column represents a SELECT column — either a plain field or an aggregate.
type Column struct {
	Field     string // field name (empty for aggregate-only like COUNT(*))
	Aggregate string // "count", "avg", "sum", "min", "max" or ""
	Metric    string // aggregate argument: "@duration", "*", etc.
	Alias     string // AS alias
}

// HasAggregate returns the first aggregate column, if any.
func (q *ParsedQuery) HasAggregate() *Column {
	for i := range q.Columns {
		if q.Columns[i].Aggregate != "" {
			return &q.Columns[i]
		}
	}
	return nil
}

// Aggregates returns all aggregate columns.
func (q *ParsedQuery) Aggregates() []Column {
	var aggs []Column
	for _, c := range q.Columns {
		if c.Aggregate != "" {
			aggs = append(aggs, c)
		}
	}
	return aggs
}

// PlainFields returns non-aggregate column field names.
func (q *ParsedQuery) PlainFields() []string {
	var fields []string
	for _, c := range q.Columns {
		if c.Aggregate == "" && c.Field != "" {
			fields = append(fields, c.Field)
		}
	}
	return fields
}

// token types
type tokenKind int

const (
	tkWord   tokenKind = iota // keyword or identifier
	tkNumber                  // integer or float
	tkString                  // 'single-quoted'
	tkOp                      // = > < >= <= != <>
	tkStar                    // *
	tkComma                   // ,
	tkLParen                  // (
	tkRParen                  // )
	tkEOF
)

type token struct {
	kind tokenKind
	val  string
}

// Parse parses a SQL SELECT statement into a ParsedQuery.
func Parse(sql string) (*ParsedQuery, error) {
	tokens, err := tokenize(sql)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	q, err := p.parse()
	if q != nil {
		q.Notes = p.notes
	}
	return q, err
}

// --- Tokenizer ---

func tokenize(sql string) ([]token, error) {
	var tokens []token
	runes := []rune(sql)
	i := 0

	for i < len(runes) {
		ch := runes[i]

		// Skip whitespace
		if unicode.IsSpace(ch) {
			i++
			continue
		}

		// Single-quoted string
		if ch == '\'' {
			j := i + 1
			for j < len(runes) && runes[j] != '\'' {
				if runes[j] == '\\' {
					j++ // skip escaped char
				}
				j++
			}
			if j >= len(runes) {
				return nil, fmt.Errorf("unterminated string at position %d", i)
			}
			tokens = append(tokens, token{tkString, string(runes[i+1 : j])})
			i = j + 1
			continue
		}

		// Operators
		if ch == '=' {
			tokens = append(tokens, token{tkOp, "="})
			i++
			continue
		}
		if ch == '!' && i+1 < len(runes) && runes[i+1] == '=' {
			tokens = append(tokens, token{tkOp, "!="})
			i += 2
			continue
		}
		if ch == '<' {
			if i+1 < len(runes) && runes[i+1] == '=' {
				tokens = append(tokens, token{tkOp, "<="})
				i += 2
			} else if i+1 < len(runes) && runes[i+1] == '>' {
				tokens = append(tokens, token{tkOp, "!="})
				i += 2
			} else {
				tokens = append(tokens, token{tkOp, "<"})
				i++
			}
			continue
		}
		if ch == '>' {
			if i+1 < len(runes) && runes[i+1] == '=' {
				tokens = append(tokens, token{tkOp, ">="})
				i += 2
			} else {
				tokens = append(tokens, token{tkOp, ">"})
				i++
			}
			continue
		}

		// Punctuation
		if ch == '*' {
			tokens = append(tokens, token{tkStar, "*"})
			i++
			continue
		}
		if ch == ',' {
			tokens = append(tokens, token{tkComma, ","})
			i++
			continue
		}
		if ch == '(' {
			tokens = append(tokens, token{tkLParen, "("})
			i++
			continue
		}
		if ch == ')' {
			tokens = append(tokens, token{tkRParen, ")"})
			i++
			continue
		}

		// Number (integer or float)
		if unicode.IsDigit(ch) {
			j := i
			for j < len(runes) && (unicode.IsDigit(runes[j]) || runes[j] == '.') {
				j++
			}
			tokens = append(tokens, token{tkNumber, string(runes[i:j])})
			i = j
			continue
		}

		// Word: identifier or keyword (allow @, ., _ in identifiers)
		if unicode.IsLetter(ch) || ch == '@' || ch == '_' {
			j := i
			for j < len(runes) && (unicode.IsLetter(runes[j]) || unicode.IsDigit(runes[j]) || runes[j] == '@' || runes[j] == '.' || runes[j] == '_' || runes[j] == '-') {
				j++
			}
			tokens = append(tokens, token{tkWord, string(runes[i:j])})
			i = j
			continue
		}

		// Double-quoted identifier
		if ch == '"' {
			j := i + 1
			for j < len(runes) && runes[j] != '"' {
				j++
			}
			if j >= len(runes) {
				return nil, fmt.Errorf("unterminated identifier at position %d", i)
			}
			tokens = append(tokens, token{tkWord, string(runes[i+1 : j])})
			i = j + 1
			continue
		}

		return nil, fmt.Errorf("unexpected character %q at position %d", string(ch), i)
	}

	tokens = append(tokens, token{tkEOF, ""})
	return tokens, nil
}

// --- Parser ---

type parser struct {
	tokens []token
	pos    int
	notes  []string
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{tkEOF, ""}
	}
	return p.tokens[p.pos]
}

func (p *parser) next() token {
	t := p.peek()
	if t.kind != tkEOF {
		p.pos++
	}
	return t
}

// afterPrevious names the token before the current one, for error messages.
func (p *parser) afterPrevious() string {
	if p.pos == 0 {
		return ""
	}
	return fmt.Sprintf(" after %q", p.tokens[p.pos-1].val)
}

func (p *parser) expectWord(word string) error {
	t := p.next()
	if t.kind != tkWord || !strings.EqualFold(t.val, word) {
		return fmt.Errorf("expected %q, got %q", word, t.val)
	}
	return nil
}

func (p *parser) isWord(word string) bool {
	t := p.peek()
	return t.kind == tkWord && strings.EqualFold(t.val, word)
}

func (p *parser) parse() (*ParsedQuery, error) {
	q := &ParsedQuery{}

	// Check for unsupported features
	for _, t := range p.tokens {
		if t.kind == tkWord {
			upper := strings.ToUpper(t.val)
			switch upper {
			case "JOIN", "INNER", "LEFT", "RIGHT", "OUTER", "CROSS":
				return nil, fmt.Errorf("JOIN is not supported — use Datadog MCP analyze_datadog_logs for complex SQL")
			case "UNION":
				return nil, fmt.Errorf("UNION is not supported — use Datadog MCP analyze_datadog_logs for complex SQL")
			case "WITH":
				return nil, fmt.Errorf("CTEs (WITH) are not supported — use Datadog MCP analyze_datadog_logs for complex SQL")
			}
		}
	}

	// SELECT
	if err := p.expectWord("SELECT"); err != nil {
		return nil, fmt.Errorf("query must start with SELECT")
	}

	columns, err := p.parseColumns()
	if err != nil {
		return nil, err
	}
	q.Columns = columns

	// FROM (required but table name is ignored)
	if p.isWord("FROM") {
		p.next() // FROM
		p.next() // table name (logs)
	}

	// WHERE
	if p.isWord("WHERE") {
		p.next() // WHERE
		filter, err := p.parseWhere()
		if err != nil {
			return nil, err
		}
		q.Filter = filter
	}

	// GROUP BY
	if p.isWord("GROUP") {
		p.next() // GROUP
		if err := p.expectWord("BY"); err != nil {
			return nil, err
		}
		groupBy, err := p.parseGroupBy()
		if err != nil {
			return nil, err
		}
		q.GroupBy = groupBy
	}

	// HAVING — e.g., HAVING COUNT(*) > 10
	if p.isWord("HAVING") {
		p.next() // HAVING
		// Skip the aggregate expression (COUNT(*), SUM(@x), etc.)
		for {
			t := p.peek()
			if t.kind == tkOp || t.kind == tkEOF || p.isWord("ORDER") || p.isWord("LIMIT") {
				break
			}
			p.next()
		}
		// Read operator and value
		if p.peek().kind == tkOp {
			q.HavingOp = p.next().val
			if p.peek().kind == tkNumber {
				v, _ := strconv.ParseFloat(p.next().val, 64)
				q.HavingValue = v
			}
		}
	}

	// ORDER BY
	if p.isWord("ORDER") {
		p.next() // ORDER
		if err := p.expectWord("BY"); err != nil {
			return nil, err
		}
		for {
			key, err := p.parseOrderKey(q.Columns)
			if err != nil {
				return nil, err
			}
			q.OrderBy = append(q.OrderBy, key)
			if p.peek().kind != tkComma {
				break
			}
			p.next() // comma
		}
	}

	// LIMIT
	if p.isWord("LIMIT") {
		p.next() // LIMIT
		t := p.next()
		if t.kind != tkNumber {
			return nil, fmt.Errorf("LIMIT requires a number, got %q", t.val)
		}
		n, err := strconv.Atoi(t.val)
		if err != nil {
			return nil, fmt.Errorf("invalid LIMIT value: %s", t.val)
		}
		q.Limit = n
	}

	// Leftover tokens mean that a clause was not understood. Everything after
	// that point (ASC, LIMIT, even WHERE) would be dropped without a sign.
	if t := p.peek(); t.kind != tkEOF {
		return nil, fmt.Errorf("unexpected %q%s", t.val, p.afterPrevious())
	}

	return q, nil
}

// parseOrderKey reads one ORDER BY key and its direction. A number is the
// position of a SELECT column.
func (p *parser) parseOrderKey(columns []Column) (OrderKey, error) {
	key := OrderKey{Order: "desc"}
	if t := p.peek(); t.kind == tkNumber {
		p.next()
		n, err := strconv.Atoi(t.val)
		if err != nil || n < 1 || n > len(columns) {
			return key, fmt.Errorf("ORDER BY position %s is not in the SELECT list", t.val)
		}
		key.Column = columns[n-1]
	} else {
		col, err := p.parseOneColumn()
		if err != nil {
			return key, fmt.Errorf("ORDER BY: %w", err)
		}
		key.Column = col
	}
	if p.isWord("DESC") || p.isWord("ASC") {
		key.Order = strings.ToLower(p.next().val)
	}
	return key, nil
}

func (p *parser) parseColumns() ([]Column, error) {
	var cols []Column
	for {
		col, err := p.parseOneColumn()
		if err != nil {
			return nil, err
		}
		cols = append(cols, col)

		if p.peek().kind != tkComma {
			break
		}
		p.next() // consume comma
	}
	return cols, nil
}

func (p *parser) parseOneColumn() (Column, error) {
	t := p.peek()

	// Star alone: SELECT *
	if t.kind == tkStar {
		p.next()
		return Column{Field: "*"}, nil
	}

	// DATE_TRUNC('unit', field) — treat as a plain field with special handling
	if t.kind == tkWord && strings.EqualFold(t.val, "DATE_TRUNC") {
		p.next() // DATE_TRUNC
		if p.peek().kind == tkLParen {
			p.next()             // (
			unit := p.next().val // 'hour' etc
			if p.peek().kind == tkComma {
				p.next() // ,
			}
			p.next() // timestamp field name
			if p.peek().kind == tkRParen {
				p.next() // )
			}
			col := Column{Field: "DATE_TRUNC_" + strings.ToLower(unit)}
			if p.isWord("AS") {
				p.next()
				col.Alias = p.next().val
			}
			return col, nil
		}
	}

	// Check if this is an aggregate function
	if t.kind == tkWord && isAggregate(t.val) {
		agg := strings.ToLower(t.val)
		p.next() // function name

		if p.peek().kind != tkLParen {
			// Not a function call — it's a field name
			col := Column{Field: t.val}
			if p.isWord("AS") {
				p.next()
				col.Alias = p.next().val
			}
			return col, nil
		}
		p.next() // (

		// Read argument
		metric := ""
		if p.peek().kind == tkStar {
			metric = "*"
			p.next()
		} else {
			metric = p.next().val
		}

		if p.peek().kind != tkRParen {
			return Column{}, fmt.Errorf("expected ) after aggregate argument")
		}
		p.next() // )

		col := Column{Aggregate: agg, Metric: metric}
		if p.isWord("AS") {
			p.next()
			col.Alias = p.next().val
		}
		return col, nil
	}

	// Plain field
	if t.kind == tkWord {
		p.next()
		col := Column{Field: t.val}
		if p.isWord("AS") {
			p.next()
			col.Alias = p.next().val
		}
		return col, nil
	}

	return Column{}, fmt.Errorf("unexpected token in SELECT: %q", t.val)
}

func isAggregate(s string) bool {
	switch strings.ToUpper(s) {
	case "COUNT", "AVG", "SUM", "MIN", "MAX":
		return true
	}
	return false
}

// parseWhere reads conditions joined by AND and OR. AND binds tighter, as in
// SQL; the query sent has the grouping written out.
func (p *parser) parseWhere() (string, error) {
	var groups []string
	for {
		var conds []string
		for {
			cond, err := p.parseCondition()
			if err != nil {
				return "", err
			}
			conds = append(conds, cond)
			if !p.isWord("AND") {
				break
			}
			p.next()
		}
		groups = append(groups, strings.Join(conds, " "))
		if len(conds) > 1 && (len(groups) > 1 || p.isWord("OR")) {
			groups[len(groups)-1] = "(" + groups[len(groups)-1] + ")"
		}
		if !p.isWord("OR") {
			break
		}
		p.next()
	}
	if len(groups) == 1 {
		return groups[0], nil
	}
	return "(" + strings.Join(groups, " OR ") + ")", nil
}

// searchValue writes a SQL value for the log search syntax. Without this, the
// words after a space would be searched as free text. A wildcard does not work
// inside double quotes, so a value that has one is escaped instead. The same
// goes for a parenthesis inside a value: it would end the term. Other values
// without a space are left as they are, and so are "a b" and [1 TO 5].
func searchValue(v string) (string, error) {
	switch {
	case quotedValue.MatchString(v), rangeValue.MatchString(v),
		!strings.ContainsFunc(v, unicode.IsSpace) && !innerParen.MatchString(v):
		return v, nil
	case boolValue.MatchString(v):
		return "", fmt.Errorf("the value '%s' would be searched as plain text: use field IN ('a', 'b'), or two conditions with AND", v)
	case strings.ContainsAny(v, `*\`):
		return escapeTerm(v), nil
	}
	return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`, nil
}

var (
	quotedValue = regexp.MustCompile(`^"([^"\\]|\\.)*"$`)
	rangeValue  = regexp.MustCompile(`^[\[{]\S+ TO \S+[\]}]$`)
	innerParen  = regexp.MustCompile(`^(\\.|[^\\(])(\\.|[^\\()])*[()]`)
	boolValue   = regexp.MustCompile(`^\(.* (OR|AND) .*\)$`)
)

// escapeTerm puts a backslash before every character that has a meaning in the
// log search syntax, except "*". A pair that is already escaped stays.
func escapeTerm(v string) string {
	var b strings.Builder
	runes := []rune(v)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == '\\' && i+1 < len(runes):
			b.WriteRune(c)
			i++
			b.WriteRune(runes[i])
		case unicode.IsLetter(c), unicode.IsDigit(c), strings.ContainsRune("*_./", c):
			b.WriteRune(c)
		default:
			b.WriteRune('\\')
			b.WriteRune(c)
		}
	}
	return b.String()
}

// parseLike reads the pattern after LIKE. "%" is the wildcard, "\%" a percent
// sign; "_" is always a plain character.
func (p *parser) parseLike(field string) (string, error) {
	v := p.next()
	if v.kind != tkString && v.kind != tkWord {
		return "", fmt.Errorf("expected a pattern after LIKE, got %q", v.val)
	}
	pattern := likePercent.ReplaceAllStringFunc(v.val, func(m string) string {
		switch m {
		case "%":
			return "*"
		case `\_`:
			return "_"
		}
		return m
	})
	if field == "message" && len(p.notes) == 0 && innerWildcard.MatchString(escapedPair.ReplaceAllString(pattern, "x")) {
		p.notes = append(p.notes, "in message a % does not match across words; write message LIKE '%a%' AND message LIKE '%b%'")
	}
	return field + ":" + escapeTerm(pattern), nil
}

var (
	likePercent   = regexp.MustCompile(`\\.|%`)
	escapedPair   = regexp.MustCompile(`\\.`)
	innerWildcard = regexp.MustCompile(`[^*]\*+[^*]`)
)

// parseIn reads the list after IN.
func (p *parser) parseIn(field string) (string, error) {
	if p.peek().kind != tkLParen {
		return "", fmt.Errorf("expected ( after IN")
	}
	p.next()
	var vals []string
	for {
		v, err := p.parseValue("IN")
		if err != nil {
			return "", err
		}
		vals = append(vals, v)
		if p.peek().kind != tkComma {
			break
		}
		p.next()
	}
	if p.peek().kind != tkRParen {
		return "", fmt.Errorf("expected ) after the IN list, got %q", p.peek().val)
	}
	p.next()
	return field + ":(" + strings.Join(vals, " OR ") + ")", nil
}

// parseValue reads the value after an operator or in an IN list.
func (p *parser) parseValue(after string) (string, error) {
	v := p.next()
	switch v.kind {
	case tkString, tkWord, tkNumber, tkStar:
		return searchValue(v.val)
	}
	return "", fmt.Errorf("expected a value after %s, got %q", after, v.val)
}

func (p *parser) parseCondition() (string, error) {
	// field op value
	if p.peek().kind == tkLParen {
		p.next()
		inner, err := p.parseWhere()
		if err != nil {
			return "", err
		}
		if p.peek().kind != tkRParen {
			return "", fmt.Errorf("expected ) in WHERE, got %q", p.peek().val)
		}
		p.next()
		return "(" + inner + ")", nil
	}

	fieldTok := p.next()
	if fieldTok.kind != tkWord {
		return "", fmt.Errorf("expected field name in WHERE, got %q", fieldTok.val)
	}
	field := fieldTok.val

	negate := ""
	if p.isWord("NOT") {
		p.next()
		negate = "-"
	}
	for word, parse := range map[string]func(string) (string, error){"IN": p.parseIn, "LIKE": p.parseLike} {
		if p.isWord(word) {
			p.next()
			cond, err := parse(field)
			return negate + cond, err
		}
	}
	if negate != "" {
		return "", fmt.Errorf("expected IN or LIKE after NOT, got %q", p.peek().val)
	}

	// Standard operator
	op := p.next()
	if op.kind != tkOp {
		return "", fmt.Errorf("expected operator after %s, got %q", field, op.val)
	}

	value, err := p.parseValue(op.val)
	if err != nil {
		return "", err
	}

	switch op.val {
	case "=":
		return field + ":" + value, nil
	case "!=":
		return "-" + field + ":" + value, nil
	case ">":
		return field + ":>" + value, nil
	case ">=":
		return field + ":>=" + value, nil
	case "<":
		return field + ":<" + value, nil
	case "<=":
		return field + ":<=" + value, nil
	default:
		return "", fmt.Errorf("unsupported operator %q", op.val)
	}
}

func (p *parser) parseGroupBy() ([]string, error) {
	var fields []string
	for {
		t := p.peek()
		// Handle DATE_TRUNC('unit', field) in GROUP BY
		if t.kind == tkWord && strings.EqualFold(t.val, "DATE_TRUNC") {
			p.next() // DATE_TRUNC
			if p.peek().kind == tkLParen {
				p.next()             // (
				unit := p.next().val // 'hour'
				if p.peek().kind == tkComma {
					p.next()
				}
				p.next() // timestamp
				if p.peek().kind == tkRParen {
					p.next()
				}
				fields = append(fields, "DATE_TRUNC_"+strings.ToLower(unit))
			}
		} else {
			t = p.next()
			if t.kind != tkWord {
				return nil, fmt.Errorf("expected field name in GROUP BY, got %q", t.val)
			}
			fields = append(fields, t.val)
		}

		if p.peek().kind != tkComma {
			break
		}
		p.next() // comma
	}
	return fields, nil
}
