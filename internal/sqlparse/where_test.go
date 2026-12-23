package sqlparse

import "testing"

func TestWhereTranslation(t *testing.T) {
	tests := []struct{ name, where, want string }{
		{"LIKE keeps the field", `service LIKE 'web%'`, `service:web*`},
		{"NOT LIKE", `service NOT LIKE '%web%'`, `-service:*web*`},
		{"LIKE with a space", `message LIKE '%not found%'`, `message:*not\ found*`},
		{"LIKE without a wildcard", `message LIKE 'not found'`, `message:not\ found`},
		{"LIKE leaves _ alone", `service LIKE 'a_b%'`, `service:a_b*`},
		{"value with a space", `message = 'not found'`, `message:"not found"`},
		{"value with a space, negated", `message != 'not found'`, `-message:"not found"`},
		{"value with a space and a wildcard", `message = 'not fo*'`, `message:not\ fo*`},
		{"value with a double quote", `message = 'say "hi" now'`, `message:"say \"hi\" now"`},
		{"value already quoted", `message = '"not found"'`, `message:"not found"`},
		{"IN with a space", `message IN ('a b', 'c')`, `message:("a b" OR c)`},
		{"AND before OR", `a = 'x' AND b = 'y' OR c = 'z'`, `((a:x b:y) OR c:z)`},
		{"OR then AND", `a = 'x' OR b = 'y' AND c = 'z'`, `(a:x OR (b:y c:z))`},
		{"three ORs", `a = 'x' OR b = 'y' OR c = 'z'`, `(a:x OR b:y OR c:z)`},
		{"NOT LIKE with parentheses", `message NOT LIKE '%(a b)%'`, `-message:*\(a\ b\)*`},
		{"LIKE with ? and :", `@url LIKE 'https://a/b?q=%'`, `@url:https\://a/b\?q\=*`},
		{"LIKE with brackets and quotes", `message LIKE '%[a] b="c%'`, `message:*\[a\]\ b\=\"c*`},
		{"LIKE with ::", `service LIKE 'A::B%'`, `service:A\:\:B*`},
		{"LIKE with an escaped pair", `service LIKE 'A\:\:B%'`, `service:A\:\:B*`},
		{"LIKE with a literal percent and _", `message LIKE '%50\% a\_b%'`, `message:*50\%\ a_b*`},
		{"LIKE in double quotes", `service LIKE "web%"`, `service:web*`},
		{"value with a colon, a space and a wildcard", `message = 'a: b*'`, `message:a\:\ b*`},
		{"range", `@code = '[400 TO 499]'`, `@code:[400 TO 499]`},
		{"double quotes only at the start", `message = '"a b" c'`, `message:"\"a b\" c"`},
		{"exact name with ::", `service = '"A::B"'`, `service:"A::B"`},
		{"wildcard name with ::", `service = 'A\:\:B*'`, `service:A\:\:B*`},
		{"NOT IN", `service NOT IN ('a', 'b c')`, `-service:(a OR "b c")`},
		{"LIKE with a leading dash", `message LIKE '-- a%'`, `message:\-\-\ a*`},
		{"value with a parenthesis", `@url != '/x(y)'`, `-@url:"/x(y)"`},
		{"value with a parenthesis and a wildcard", `@url = '/x(y)*'`, `@url:/x\(y\)*`},
		{"value with escaped parentheses", `@url = '/x\(y\)'`, `@url:/x\(y\)`},
		{"value that is a group", `service = '(a)'`, `service:(a)`},
		{"parentheses", `a = 'x' AND (b = 'y' OR c = 'z')`, `a:x ((b:y OR c:z))`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q, err := Parse(`SELECT service, COUNT(*) FROM logs WHERE ` + tt.where + ` GROUP BY service LIMIT 5`)
			if err != nil {
				t.Fatal(err)
			}
			if q.Filter != tt.want {
				t.Errorf("Where = %s, want %s", q.Filter, tt.want)
			}
			if len(q.GroupBy) != 1 {
				t.Errorf("GroupBy = %v", q.GroupBy)
			}
		})
	}
}

func TestWhereIncomplete(t *testing.T) {
	for _, where := range []string{``, `a = 'x' AND`, `a = 'x' OR`, `(a = 'x'`, `a LIKE`, `a NOT LIKE`, `a =`, `a = 'x' AND b =`, `a >`, `a IN (`, `a IN ()`, `a IN ('x'`, `a NOT IN (`, `a NOT = 'x'`, `a = '(x OR y)'`, `a = '(x AND y)'`, `a = )`} {
		if q, err := Parse(`SELECT COUNT(*) FROM logs WHERE ` + where); err == nil {
			t.Errorf("WHERE %s: accepted as %q", where, q.Filter)
		}
	}
}

func TestLikeAcrossWordsInMessage(t *testing.T) {
	for where, want := range map[string]int{
		`message LIKE '%a%b%'`:                         1,
		`message LIKE '%x\*y%'`:                        0,
		`message LIKE '%a%b%' OR message LIKE '%c%d%'`: 1,
		`message LIKE '%a b%'`:                         0,
		`message LIKE '%%a%%'`:                         0,
		`@path LIKE '/a/%b%'`:                          0,
		`message LIKE '%a\% b%'`:                       0,
	} {
		q, err := Parse(`SELECT COUNT(*) FROM logs WHERE ` + where)
		if err != nil {
			t.Fatal(err)
		}
		if len(q.Notes) != want {
			t.Errorf("%s: notes %v, want %d", where, q.Notes, want)
		}
	}
}
