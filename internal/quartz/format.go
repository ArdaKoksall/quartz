package quartz

import (
	"bytes"
	"fmt"
	"os"
	"strings"
)

// FormatSchema formats quartz/schema.quartz canonically.
// When checkOnly is true, the file is not modified and changed reports whether formatting is needed.
func FormatSchema(checkOnly bool) (bool, error) {
	path := workspacePaths().SchemaPath
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	doc, err := parseSchemaWithPath(strings.NewReader(normalized), path)
	if err != nil {
		return false, err
	}

	var formatted string
	if containsComments(normalized) {
		formatted = formatPreservingComments(normalized)
	} else {
		formatted = formatSchemaDoc(doc)
	}
	// Verify formatted output still parses cleanly.
	if _, err := parseSchemaWithPath(strings.NewReader(formatted), path); err != nil {
		return false, fmt.Errorf("internal format verification failed: %w", err)
	}

	if bytes.Equal(raw, []byte(formatted)) {
		return false, nil
	}
	if checkOnly {
		return true, nil
	}
	if err := os.WriteFile(path, []byte(formatted), 0644); err != nil {
		return false, err
	}
	return true, nil
}

func formatSchemaDoc(doc schemaDoc) string {
	var b strings.Builder
	first := true
	for _, e := range doc.enums {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		fmt.Fprintf(&b, "enum %s {\n", e.name)
		for _, v := range e.values {
			fmt.Fprintf(&b, "  %s\n", v)
		}
		b.WriteString("}\n")
	}
	for _, t := range doc.tables {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		fmt.Fprintf(&b, "table %s {\n", t.name)
		for _, c := range t.columns {
			b.WriteString("  ")
			b.WriteString(c.typ.name)
			if c.nullable {
				b.WriteByte('?')
			}
			b.WriteByte(' ')
			b.WriteString(c.name)
			attrs := formatColumnAttributes(c)
			if len(attrs) > 0 {
				b.WriteString(": ")
				b.WriteString(strings.Join(attrs, " "))
			}
			b.WriteByte('\n')
		}
		if len(t.indexes) > 0 || len(t.checks) > 0 {
			if len(t.columns) > 0 {
				b.WriteByte('\n')
			}
			for _, idx := range t.indexes {
				kind := "@@index"
				if idx.unique {
					kind = "@@unique"
				}
				fmt.Fprintf(&b, "  %s(%s)\n", kind, strings.Join(idx.columns, ", "))
			}
			for _, chk := range t.checks {
				fmt.Fprintf(&b, "  @@check(%s)\n", chk.expr.quartzExpr())
			}
		}
		b.WriteString("}\n")
	}
	return b.String()
}

func formatColumnAttributes(c column) []string {
	var attrs []string
	if c.primaryKey {
		attrs = append(attrs, "@id")
	}
	if c.unique {
		attrs = append(attrs, "@unique")
	}
	if c.index {
		attrs = append(attrs, "@index")
	}
	if c.autoInc {
		attrs = append(attrs, "@default(autoinc())")
	} else if c.defaultVal != nil {
		attrs = append(attrs, "@default("+c.defaultVal.quartz()+")")
	}
	if len(c.checks) > 0 {
		ordered := append([]fieldCheck(nil), c.checks...)
		sortFieldChecks(ordered)
		for _, chk := range ordered {
			attrs = append(attrs, chk.quartz())
		}
	}
	if c.reference != nil {
		attrs = append(attrs, formatReference(c.reference))
	}
	return attrs
}

func formatReference(ref *reference) string {
	parts := []string{ref.table + "." + ref.field}
	if name := quartzActionName(ref.onDelete); name != "" {
		parts = append(parts, "onDelete: "+name)
	}
	if name := quartzActionName(ref.onUpdate); name != "" {
		parts = append(parts, "onUpdate: "+name)
	}
	return "@references(" + strings.Join(parts, ", ") + ")"
}

func quartzActionName(sqlAction string) string {
	switch sqlAction {
	case "CASCADE":
		return "Cascade"
	case "SET NULL":
		return "SetNull"
	case "RESTRICT":
		return "Restrict"
	default:
		return ""
	}
}

func containsComments(src string) bool {
	inString := false
	for i := 0; i < len(src); i++ {
		if inString {
			if src[i] == '\\' && i+1 < len(src) {
				i++
				continue
			}
			if src[i] == '"' {
				inString = false
			}
			continue
		}
		if src[i] == '"' {
			inString = true
			continue
		}
		if src[i] == '/' && i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
			return true
		}
	}
	return false
}

func formatPreservingComments(src string) string {
	lines := strings.Split(src, "\n")
	var out []string
	depth := 0
	inBlockComment := false
	blankRun := 0

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			if len(out) > 0 && blankRun == 0 {
				out = append(out, "")
				blankRun++
			}
			continue
		}
		blankRun = 0
		leadingCloseIdx := leadingCloseBraceIndex(trimmed, inBlockComment)
		if leadingCloseIdx >= 0 && depth > 0 {
			depth--
		}
		indent := strings.Repeat("  ", depth)
		out = append(out, indent+trimmed)

		// Track brace depth & block comments across the line, ignoring strings and line comments.
		inString := false
		for i := 0; i < len(trimmed); i++ {
			if inBlockComment {
				if trimmed[i] == '*' && i+1 < len(trimmed) && trimmed[i+1] == '/' {
					inBlockComment = false
					i++
				}
				continue
			}
			if inString {
				if trimmed[i] == '\\' && i+1 < len(trimmed) {
					i++
					continue
				}
				if trimmed[i] == '"' {
					inString = false
				}
				continue
			}
			switch {
			case trimmed[i] == '"':
				inString = true
			case trimmed[i] == '/' && i+1 < len(trimmed) && trimmed[i+1] == '/':
				i = len(trimmed)
			case trimmed[i] == '/' && i+1 < len(trimmed) && trimmed[i+1] == '*':
				inBlockComment = true
				i++
			case trimmed[i] == '{':
				depth++
			case trimmed[i] == '}':
				if i != leadingCloseIdx && depth > 0 {
					depth--
				}
			}
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// leadingCloseBraceIndex returns the byte index of a leading '}' after optional
// leading whitespace and inline block comments, or -1 if the first code token is not '}'.
func leadingCloseBraceIndex(trimmed string, inBlockComment bool) int {
	inBlock := inBlockComment
	for i := 0; i < len(trimmed); i++ {
		if inBlock {
			if trimmed[i] == '*' && i+1 < len(trimmed) && trimmed[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		c := trimmed[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c == '/' && i+1 < len(trimmed) && trimmed[i+1] == '*' {
			inBlock = true
			i++
			continue
		}
		if c == '}' {
			return i
		}
		return -1
	}
	return -1
}
