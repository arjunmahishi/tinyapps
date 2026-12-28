package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

var (
	// ErrMultipleStatements matches the error Python's sqlite3 raises when
	// execute() receives more than one statement.
	ErrMultipleStatements = errors.New("You can only execute one statement at a time.")
	// ErrNullCharacter matches Python's sqlite3 error for queries with NUL.
	ErrNullCharacter = errors.New("the query contains a null character")
)

// Query runs one statement against an app database. It rejects multiple
// statements before asking the driver to prepare or execute the query.
func Query(ctx context.Context, database *sql.DB, query string, args ...any) (*sql.Rows, error) {
	if err := CheckSingleStatement(query); err != nil {
		return nil, err
	}
	return database.QueryContext(ctx, query, args...)
}

// CheckSingleStatement reports whether query contains at most one statement,
// allowing whitespace and comments after the terminating semicolon.
func CheckSingleStatement(query string) error {
	if strings.IndexByte(query, 0) >= 0 {
		return ErrNullCharacter
	}

	end := firstStatementEnd(query)
	if end < 0 {
		return nil
	}
	if hasTrailingSQL(query[end+1:]) {
		return ErrMultipleStatements
	}
	return nil
}

// firstStatementEnd returns the index of the semicolon ending the first
// statement, skipping leading empty statements and comments. It returns -1 if
// no statement terminator is present.
func firstStatementEnd(query string) int {
	i := 0
	for i < len(query) {
		switch {
		case isSpace(query[i]):
			i++
		case query[i] == ';':
			i++
		case query[i] == '-' && i+1 < len(query) && query[i+1] == '-':
			i = lineCommentEnd(query, i)
		case query[i] == '/' && i+1 < len(query) && query[i+1] == '*':
			i = blockCommentEnd(query, i)
		default:
			goto statement
		}
	}
	return -1

statement:
	const (
		triggerStart = iota
		triggerAfterExplain
		triggerAfterQuery
		triggerAfterPlan
		triggerAfterCreate
		triggerHeader
		triggerBody
		triggerDone
		triggerNone
	)
	triggerState := triggerStart
	bodyDepth := 0
	caseDepth := 0

	for i < len(query) {
		c := query[i]
		switch {
		case isSpace(c):
			i++
		case c == '-' && i+1 < len(query) && query[i+1] == '-':
			i = lineCommentEnd(query, i)
		case c == '/' && i+1 < len(query) && query[i+1] == '*':
			i = blockCommentEnd(query, i)
		case c == '\'' || c == '"' || c == '`':
			if triggerState < triggerHeader {
				triggerState = triggerNone
			}
			i = quotedEnd(query, i, c)
		case c == '[':
			if triggerState < triggerHeader {
				triggerState = triggerNone
			}
			i = quotedEnd(query, i, ']')
		case isIdentStart(c):
			start := i
			i++
			for i < len(query) && isIdentContinue(query[i]) {
				i++
			}
			word := query[start:i]
			switch triggerState {
			case triggerStart, triggerAfterExplain, triggerAfterQuery, triggerAfterPlan:
				switch {
				case triggerState == triggerStart && strings.EqualFold(word, "EXPLAIN"):
					triggerState = triggerAfterExplain
				case triggerState == triggerAfterExplain && strings.EqualFold(word, "QUERY"):
					triggerState = triggerAfterQuery
				case triggerState == triggerAfterQuery && strings.EqualFold(word, "PLAN"):
					triggerState = triggerAfterPlan
				case triggerState != triggerAfterQuery && strings.EqualFold(word, "CREATE"):
					triggerState = triggerAfterCreate
				default:
					triggerState = triggerNone
				}
			case triggerAfterCreate:
				switch {
				case strings.EqualFold(word, "TRIGGER"):
					triggerState = triggerHeader
				case strings.EqualFold(word, "TEMP"), strings.EqualFold(word, "TEMPORARY"):
				default:
					triggerState = triggerNone
				}
			case triggerHeader:
				switch {
				case strings.EqualFold(word, "CASE"):
					caseDepth++
				case caseDepth > 0 && strings.EqualFold(word, "END"):
					caseDepth--
				case caseDepth == 0 && strings.EqualFold(word, "BEGIN"):
					triggerState = triggerBody
					bodyDepth = 1
				}
			case triggerBody:
				switch {
				case strings.EqualFold(word, "CASE"):
					bodyDepth++
				case strings.EqualFold(word, "END"):
					bodyDepth--
					if bodyDepth == 0 {
						triggerState = triggerDone
					}
				}
			}
		case c == ';':
			if triggerState == triggerBody {
				i++
				continue
			}
			return i
		default:
			if triggerState < triggerHeader {
				triggerState = triggerNone
			}
			i++
		}
	}
	return -1
}

func hasTrailingSQL(tail string) bool {
	for i := 0; i < len(tail); {
		switch tail[i] {
		case ' ', '\t', '\f', '\n', '\r':
			i++
		case '-':
			if i+1 < len(tail) && tail[i+1] == '-' {
				i = lineCommentEnd(tail, i)
			} else {
				return true
			}
		case '/':
			if i+1 < len(tail) && tail[i+1] == '*' {
				i = blockCommentEnd(tail, i)
			} else {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\f' || c == '\n' || c == '\r'
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentContinue(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9'
}

func quotedEnd(query string, i int, close byte) int {
	for j := i + 1; j < len(query); j++ {
		if query[j] != close {
			continue
		}
		if close != ']' && j+1 < len(query) && query[j+1] == close {
			j++
			continue
		}
		return j + 1
	}
	return len(query)
}

func lineCommentEnd(query string, i int) int {
	for j := i + 2; j < len(query); j++ {
		if query[j] == '\n' {
			return j + 1
		}
	}
	return len(query)
}

func blockCommentEnd(query string, i int) int {
	for j := i + 2; j+1 < len(query); j++ {
		if query[j] == '*' && query[j+1] == '/' {
			return j + 2
		}
	}
	return len(query)
}
