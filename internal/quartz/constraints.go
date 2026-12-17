package quartz

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/scanner"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type checkKind string

const (
	checkMinLen      checkKind = "minLen"
	checkMaxLen      checkKind = "maxLen"
	checkPattern     checkKind = "pattern"
	checkMin         checkKind = "min"
	checkMax         checkKind = "max"
	checkPositive    checkKind = "positive"
	checkNegative    checkKind = "negative"
	checkNonNegative checkKind = "nonNegative"
)

var fieldCheckOrder = []checkKind{
	checkMinLen,
	checkMaxLen,
	checkPattern,
	checkPositive,
	checkNegative,
	checkNonNegative,
	checkMin,
	checkMax,
}

type fieldCheck struct {
	kind  checkKind
	value string
}

type namedCheck struct {
	name    string
	exprSQL string
}

type tableCheck struct {
	expr checkExpr
}

type checkExpr interface {
	sqlExpr() string
	quartzExpr() string
	referencedFields() []string
}

type checkLogicExpr struct {
	op    string // "&&" or "||"
	left  checkExpr
	right checkExpr
}

type checkCompareExpr struct {
	op    string // "==", "!=", "<", "<=", ">", ">="
	left  checkOperand
	right checkOperand
}

type operandKind int

const (
	operandField operandKind = iota + 1
	operandInt
	operandFloat
	operandString
	operandBool
	operandNull
	operandEnum
)

type checkOperand struct {
	kind  operandKind
	value string
}

func truncatePGIdentifier(candidate string) string {
	if len(candidate) <= 63 {
		return candidate
	}
	sum := sha256.Sum256([]byte(candidate))
	hash := hex.EncodeToString(sum[:4])
	maxBase := 63 - 1 - len(hash)
	base := candidate[:maxBase]
	for len(base) > 0 && (base[len(base)-1]&0xC0) == 0x80 {
		base = base[:len(base)-1]
	}
	return base + "_" + hash
}

func checkConstraintName(tableName, colName string, kind checkKind) string {
	return truncatePGIdentifier("chk_" + tableName + "_" + colName + "_" + string(kind))
}

func tableCheckConstraintName(tableName string, chk tableCheck) string {
	expr := chk.expr.quartzExpr()
	sum := sha256.Sum256([]byte(expr))
	hash := hex.EncodeToString(sum[:4])
	fields := chk.expr.referencedFields()
	if len(fields) > 0 && len(fields) <= 2 {
		return truncatePGIdentifier("chk_" + tableName + "_" + strings.Join(fields, "_") + "_" + hash)
	}
	return truncatePGIdentifier("chk_" + tableName + "_check_" + hash)
}

func (fc fieldCheck) quartz() string {
	switch fc.kind {
	case checkMinLen, checkMaxLen, checkMin, checkMax:
		return fmt.Sprintf("@%s(%s)", fc.kind, fc.value)
	case checkPattern:
		return fmt.Sprintf("@pattern(%s)", strconv.Quote(fc.value))
	case checkPositive, checkNegative, checkNonNegative:
		return "@" + string(fc.kind)
	default:
		return ""
	}
}

func (fc fieldCheck) sqlExpr(col column) string {
	id := pgx.Identifier{col.name}.Sanitize()
	switch fc.kind {
	case checkMinLen:
		if col.typ.name == "Bytes" {
			return fmt.Sprintf("octet_length(%s) >= %s", id, fc.value)
		}
		return fmt.Sprintf("char_length(%s) >= %s", id, fc.value)
	case checkMaxLen:
		if col.typ.name == "Bytes" {
			return fmt.Sprintf("octet_length(%s) <= %s", id, fc.value)
		}
		return fmt.Sprintf("char_length(%s) <= %s", id, fc.value)
	case checkPattern:
		return fmt.Sprintf("%s ~ %s", id, quoteSQLString(fc.value))
	case checkMin:
		return fmt.Sprintf("%s >= %s", id, fc.value)
	case checkMax:
		return fmt.Sprintf("%s <= %s", id, fc.value)
	case checkPositive:
		return fmt.Sprintf("%s > 0", id)
	case checkNegative:
		return fmt.Sprintf("%s < 0", id)
	case checkNonNegative:
		return fmt.Sprintf("%s >= 0", id)
	default:
		return ""
	}
}

func (t table) allChecks() []namedCheck {
	var out []namedCheck
	for _, col := range t.columns {
		for _, chk := range col.checks {
			out = append(out, namedCheck{
				name:    checkConstraintName(t.name, col.name, chk.kind),
				exprSQL: chk.sqlExpr(col),
			})
		}
	}
	for _, chk := range t.checks {
		out = append(out, namedCheck{
			name:    tableCheckConstraintName(t.name, chk),
			exprSQL: chk.expr.sqlExpr(),
		})
	}
	return out
}

func (nc namedCheck) constraintSQL() string {
	return fmt.Sprintf("CONSTRAINT %s CHECK (%s)", pgx.Identifier{nc.name}.Sanitize(), nc.exprSQL)
}

func (nc namedCheck) addSQL(tableName string) string {
	return fmt.Sprintf("ALTER TABLE %s ADD %s", pgx.Identifier{tableName}.Sanitize(), nc.constraintSQL())
}

func dropCheckSQL(tableName, constraintName string) string {
	return fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s",
		pgx.Identifier{tableName}.Sanitize(), pgx.Identifier{constraintName}.Sanitize())
}

func (e checkLogicExpr) sqlExpr() string {
	op := "AND"
	if e.op == "||" {
		op = "OR"
	}
	left := e.left.sqlExpr()
	right := e.right.sqlExpr()
	if e.op == "&&" {
		if l, ok := e.left.(checkLogicExpr); ok && l.op == "||" {
			left = "(" + left + ")"
		}
		if r, ok := e.right.(checkLogicExpr); ok && r.op == "||" {
			right = "(" + right + ")"
		}
	}
	return left + " " + op + " " + right
}

func (e checkLogicExpr) quartzExpr() string {
	left := e.left.quartzExpr()
	right := e.right.quartzExpr()
	if e.op == "&&" {
		if l, ok := e.left.(checkLogicExpr); ok && l.op == "||" {
			left = "(" + left + ")"
		}
		if r, ok := e.right.(checkLogicExpr); ok && r.op == "||" {
			right = "(" + right + ")"
		}
	}
	return left + " " + e.op + " " + right
}

func (e checkLogicExpr) referencedFields() []string {
	var out []string
	for _, f := range append(e.left.referencedFields(), e.right.referencedFields()...) {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

func (e checkCompareExpr) sqlExpr() string {
	if e.right.kind == operandNull {
		if e.op == "==" {
			return e.left.sqlExpr() + " IS NULL"
		}
		return e.left.sqlExpr() + " IS NOT NULL"
	}
	if e.left.kind == operandNull {
		if e.op == "==" {
			return e.right.sqlExpr() + " IS NULL"
		}
		return e.right.sqlExpr() + " IS NOT NULL"
	}
	sqlOp := e.op
	switch e.op {
	case "==":
		sqlOp = "="
	case "!=":
		sqlOp = "<>"
	}
	return e.left.sqlExpr() + " " + sqlOp + " " + e.right.sqlExpr()
}

func (e checkCompareExpr) quartzExpr() string {
	return e.left.quartzExpr() + " " + e.op + " " + e.right.quartzExpr()
}

func (e checkCompareExpr) referencedFields() []string {
	var out []string
	if e.left.kind == operandField {
		out = append(out, e.left.value)
	}
	if e.right.kind == operandField && !slices.Contains(out, e.right.value) {
		out = append(out, e.right.value)
	}
	return out
}

func (o checkOperand) sqlExpr() string {
	switch o.kind {
	case operandField:
		return pgx.Identifier{o.value}.Sanitize()
	case operandInt, operandFloat, operandBool:
		return o.value
	case operandString, operandEnum:
		return quoteSQLString(o.value)
	case operandNull:
		return "NULL"
	default:
		return ""
	}
}

func (o checkOperand) quartzExpr() string {
	switch o.kind {
	case operandField, operandInt, operandFloat, operandBool, operandEnum:
		return o.value
	case operandString:
		return strconv.Quote(o.value)
	case operandNull:
		return "null"
	default:
		return ""
	}
}

func isNumericType(typeName string) bool {
	switch typeName {
	case "Int", "BigInt", "Float", "Decimal":
		return true
	default:
		return false
	}
}

func isOrderableType(typ fieldType) bool {
	if typ.isEnum {
		return false
	}
	switch typ.name {
	case "Int", "BigInt", "Float", "Decimal", "String", "DateTime":
		return true
	default:
		return false
	}
}

var quartzCheckHashSuffix = regexp.MustCompile(`_[0-9a-f]{8}$`)

// isQuartzManagedCheck reports whether conName matches Quartz's generated CHECK naming convention for tableName.
func isQuartzManagedCheck(tableName, conName string) bool {
	if !strings.HasPrefix(conName, "chk_") {
		return false
	}
	// Truncated identifier (len <= 63) always ends with _<8hex>.
	if quartzCheckHashSuffix.MatchString(conName) {
		prefix := "chk_" + tableName + "_"
		maxBase := 63 - 9
		if len(prefix) > maxBase {
			prefix = prefix[:maxBase]
		}
		return strings.HasPrefix(conName, prefix)
	}
	prefix := "chk_" + tableName + "_"
	if !strings.HasPrefix(conName, prefix) {
		return false
	}
	for _, kind := range fieldCheckOrder {
		if strings.HasSuffix(conName, "_"+string(kind)) {
			return true
		}
	}
	return false
}

func parseRat(value string) (*big.Rat, bool) {
	trimmed := strings.TrimSpace(value)
	if !isStrictSQLNumber(trimmed) {
		return nil, false
	}
	return new(big.Rat).SetString(trimmed)
}

func (p *schemaParser) parseLenArg(attr string) (string, error) {
	if !p.take("(") {
		return "", p.errorf("expected '(' after @%s", attr)
	}
	if p.token == '-' {
		return "", p.errorf("@%s requires a non-negative integer", attr)
	}
	if p.token != scanner.Int {
		return "", p.errorf("@%s requires a non-negative integer", attr)
	}
	raw := p.TokenText()
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return "", p.errorf("@%s requires a non-negative integer", attr)
	}
	p.token = p.Scan()
	if !p.take(")") {
		return "", p.errorf("expected ')' to close @%s(...)", attr)
	}
	return strconv.FormatInt(n, 10), nil
}

func (p *schemaParser) parseNumberArg(attr string) (string, error) {
	if !p.take("(") {
		return "", p.errorf("expected '(' after @%s", attr)
	}
	neg := false
	if p.token == '-' {
		neg = true
		p.token = p.Scan()
	}
	if p.token != scanner.Int && p.token != scanner.Float {
		return "", p.errorf("@%s requires a numeric literal", attr)
	}
	raw := p.TokenText()
	if neg {
		raw = "-" + raw
	}
	p.token = p.Scan()
	if !p.take(")") {
		return "", p.errorf("expected ')' to close @%s(...)", attr)
	}
	return raw, nil
}

func (p *schemaParser) parsePatternArg() (string, error) {
	if !p.take("(") {
		return "", p.errorf("expected '(' after @pattern")
	}
	if p.token != scanner.String {
		return "", p.errorf("@pattern requires a quoted regular expression string")
	}
	unquoted, err := strconv.Unquote(p.TokenText())
	if err != nil {
		return "", p.errorf("invalid string literal in @pattern: %v", err)
	}
	if _, err := regexp.Compile(unquoted); err != nil {
		return "", p.errorf("invalid regular expression in @pattern: %v", err)
	}
	p.token = p.Scan()
	if !p.take(")") {
		return "", p.errorf("expected ')' to close @pattern(...)")
	}
	return unquoted, nil
}

func (p *schemaParser) parseTableCheck() (tableCheck, error) {
	if !p.take("(") {
		return tableCheck{}, p.errorf("expected '(' after @@check")
	}
	expr, err := p.parseCheckOr()
	if err != nil {
		return tableCheck{}, err
	}
	if !p.take(")") {
		return tableCheck{}, p.errorf("expected ')' to close @@check(...)")
	}
	return tableCheck{expr: expr}, nil
}

func (p *schemaParser) parseCheckOr() (checkExpr, error) {
	left, err := p.parseCheckAnd()
	if err != nil {
		return nil, err
	}
	for p.token == '|' && p.Peek() == '|' {
		p.token = p.Scan()
		p.token = p.Scan()
		right, err := p.parseCheckAnd()
		if err != nil {
			return nil, err
		}
		left = checkLogicExpr{op: "||", left: left, right: right}
	}
	return left, nil
}

func (p *schemaParser) parseCheckAnd() (checkExpr, error) {
	left, err := p.parseCheckAtom()
	if err != nil {
		return nil, err
	}
	for p.token == '&' && p.Peek() == '&' {
		p.token = p.Scan()
		p.token = p.Scan()
		right, err := p.parseCheckAtom()
		if err != nil {
			return nil, err
		}
		left = checkLogicExpr{op: "&&", left: left, right: right}
	}
	return left, nil
}

func (p *schemaParser) parseCheckAtom() (checkExpr, error) {
	if p.take("(") {
		expr, err := p.parseCheckOr()
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, p.errorf("expected ')' in @@check expression")
		}
		return expr, nil
	}
	left, err := p.parseCheckOperand()
	if err != nil {
		return nil, err
	}
	op, err := p.parseCheckOperator()
	if err != nil {
		return nil, err
	}
	right, err := p.parseCheckOperand()
	if err != nil {
		return nil, err
	}
	return checkCompareExpr{op: op, left: left, right: right}, nil
}

func (p *schemaParser) parseCheckOperator() (string, error) {
	switch p.token {
	case '=':
		if p.Peek() != '=' {
			return "", p.errorf("use '==' for equality in @@check")
		}
		p.token = p.Scan()
		p.token = p.Scan()
		return "==", nil
	case '!':
		if p.Peek() != '=' {
			return "", p.errorf("expected '!=' in @@check")
		}
		p.token = p.Scan()
		p.token = p.Scan()
		return "!=", nil
	case '<':
		if p.Peek() == '=' {
			p.token = p.Scan()
			p.token = p.Scan()
			return "<=", nil
		}
		p.token = p.Scan()
		return "<", nil
	case '>':
		if p.Peek() == '=' {
			p.token = p.Scan()
			p.token = p.Scan()
			return ">=", nil
		}
		p.token = p.Scan()
		return ">", nil
	default:
		return "", p.errorf("expected comparison operator (==, !=, <, <=, >, >=) in @@check")
	}
}

func (p *schemaParser) parseCheckOperand() (checkOperand, error) {
	switch p.token {
	case scanner.String:
		unquoted, err := strconv.Unquote(p.TokenText())
		if err != nil {
			return checkOperand{}, p.errorf("invalid string literal in @@check: %v", err)
		}
		p.token = p.Scan()
		return checkOperand{kind: operandString, value: unquoted}, nil
	case '-':
		p.token = p.Scan()
		switch p.token {
		case scanner.Int:
			val := "-" + p.TokenText()
			p.token = p.Scan()
			return checkOperand{kind: operandInt, value: val}, nil
		case scanner.Float:
			val := "-" + p.TokenText()
			p.token = p.Scan()
			return checkOperand{kind: operandFloat, value: val}, nil
		default:
			return checkOperand{}, p.errorf("expected number after '-' in @@check")
		}
	case scanner.Int:
		val := p.TokenText()
		p.token = p.Scan()
		return checkOperand{kind: operandInt, value: val}, nil
	case scanner.Float:
		val := p.TokenText()
		p.token = p.Scan()
		return checkOperand{kind: operandFloat, value: val}, nil
	case scanner.Ident:
		ident := p.TokenText()
		p.token = p.Scan()
		switch ident {
		case "true", "false":
			return checkOperand{kind: operandBool, value: ident}, nil
		case "null":
			return checkOperand{kind: operandNull}, nil
		default:
			return checkOperand{kind: operandField, value: ident}, nil
		}
	default:
		return checkOperand{}, p.errorf("expected field name or literal in @@check")
	}
}

func validateColumnChecks(tableName string, col column) error {
	if len(col.checks) == 0 {
		return nil
	}
	var (
		hasMinLen, hasMaxLen bool
		minLenVal, maxLenVal int64
		hasMin, hasMax       bool
		minVal, maxVal       *big.Rat
		hasPositive          bool
		hasNegative          bool
		hasNonNegative       bool
		patternExpr          *regexp.Regexp
	)
	for _, chk := range col.checks {
		switch chk.kind {
		case checkMinLen, checkMaxLen:
			if col.typ.name != "String" && col.typ.name != "Bytes" {
				return fmt.Errorf("%s: %s.%s: @%s requires a String or Bytes field", schemaPath, tableName, col.name, chk.kind)
			}
			n, err := strconv.ParseInt(chk.value, 10, 64)
			if err != nil || n < 0 {
				return fmt.Errorf("%s: %s.%s: @%s requires a non-negative integer", schemaPath, tableName, col.name, chk.kind)
			}
			if chk.kind == checkMinLen {
				hasMinLen = true
				minLenVal = n
			} else {
				hasMaxLen = true
				maxLenVal = n
			}
		case checkPattern:
			if col.typ.name != "String" {
				return fmt.Errorf("%s: %s.%s: @pattern requires a String field", schemaPath, tableName, col.name)
			}
			re, err := regexp.Compile(chk.value)
			if err != nil {
				return fmt.Errorf("%s: %s.%s: invalid @pattern: %v", schemaPath, tableName, col.name, err)
			}
			patternExpr = re
		case checkMin, checkMax:
			if !isNumericType(col.typ.name) {
				return fmt.Errorf("%s: %s.%s: @%s requires an Int, BigInt, Float, or Decimal field", schemaPath, tableName, col.name, chk.kind)
			}
			if err := validateNumericBound(tableName, col, string(chk.kind), chk.value); err != nil {
				return err
			}
			r, ok := parseRat(chk.value)
			if !ok {
				return fmt.Errorf("%s: %s.%s: invalid number %q in @%s", schemaPath, tableName, col.name, chk.value, chk.kind)
			}
			if chk.kind == checkMin {
				hasMin = true
				minVal = r
			} else {
				hasMax = true
				maxVal = r
			}
		case checkPositive:
			if !isNumericType(col.typ.name) {
				return fmt.Errorf("%s: %s.%s: @positive requires an Int, BigInt, Float, or Decimal field", schemaPath, tableName, col.name)
			}
			hasPositive = true
		case checkNegative:
			if !isNumericType(col.typ.name) {
				return fmt.Errorf("%s: %s.%s: @negative requires an Int, BigInt, Float, or Decimal field", schemaPath, tableName, col.name)
			}
			hasNegative = true
		case checkNonNegative:
			if !isNumericType(col.typ.name) {
				return fmt.Errorf("%s: %s.%s: @nonNegative requires an Int, BigInt, Float, or Decimal field", schemaPath, tableName, col.name)
			}
			hasNonNegative = true
		}
	}

	if hasMinLen && hasMaxLen && minLenVal > maxLenVal {
		return fmt.Errorf("%s: %s.%s: @minLen(%d) cannot be greater than @maxLen(%d)", schemaPath, tableName, col.name, minLenVal, maxLenVal)
	}
	if hasPositive && hasNegative {
		return fmt.Errorf("%s: %s.%s: @positive and @negative contradict each other", schemaPath, tableName, col.name)
	}
	if hasNegative && hasNonNegative {
		return fmt.Errorf("%s: %s.%s: @negative and @nonNegative contradict each other", schemaPath, tableName, col.name)
	}
	zero := big.NewRat(0, 1)
	if hasMin && hasMax && minVal.Cmp(maxVal) > 0 {
		return fmt.Errorf("%s: %s.%s: @min cannot be greater than @max", schemaPath, tableName, col.name)
	}
	if hasPositive && hasMax && maxVal.Cmp(zero) <= 0 {
		return fmt.Errorf("%s: %s.%s: @positive contradicts @max(%s)", schemaPath, tableName, col.name, maxVal.RatString())
	}
	if hasNonNegative && hasMax && maxVal.Cmp(zero) < 0 {
		return fmt.Errorf("%s: %s.%s: @nonNegative contradicts @max(%s)", schemaPath, tableName, col.name, maxVal.RatString())
	}
	if hasNegative && hasMin && minVal.Cmp(zero) >= 0 {
		return fmt.Errorf("%s: %s.%s: @negative contradicts @min(%s)", schemaPath, tableName, col.name, minVal.RatString())
	}

	// Verify literal defaults satisfy field constraints.
	if col.defaultVal != nil {
		switch col.defaultVal.kind {
		case defaultString:
			if col.typ.name == "String" {
				n := int64(utf8.RuneCountInString(col.defaultVal.value))
				if hasMinLen && n < minLenVal {
					return fmt.Errorf("%s: %s.%s: @default(%q) violates @minLen(%d)", schemaPath, tableName, col.name, col.defaultVal.value, minLenVal)
				}
				if hasMaxLen && n > maxLenVal {
					return fmt.Errorf("%s: %s.%s: @default(%q) violates @maxLen(%d)", schemaPath, tableName, col.name, col.defaultVal.value, maxLenVal)
				}
				if patternExpr != nil && !patternExpr.MatchString(col.defaultVal.value) {
					return fmt.Errorf("%s: %s.%s: @default(%q) violates @pattern", schemaPath, tableName, col.name, col.defaultVal.value)
				}
			} else if col.typ.name == "Decimal" {
				if err := validateNumericDefaultAgainstChecks(tableName, col, col.defaultVal.value, hasMin, minVal, hasMax, maxVal, hasPositive, hasNegative, hasNonNegative); err != nil {
					return err
				}
			}
		case defaultInt, defaultFloat:
			if err := validateNumericDefaultAgainstChecks(tableName, col, col.defaultVal.value, hasMin, minVal, hasMax, maxVal, hasPositive, hasNegative, hasNonNegative); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateNumericBound(tableName string, col column, attr, value string) error {
	switch col.typ.name {
	case "Int":
		if !isStrictSQLInt(value) {
			return fmt.Errorf("%s: %s.%s: @%s on Int requires a base-10 integer", schemaPath, tableName, col.name, attr)
		}
		if _, err := strconv.ParseInt(value, 10, 32); err != nil {
			return fmt.Errorf("%s: %s.%s: @%s(%s) is out of Int range", schemaPath, tableName, col.name, attr, value)
		}
	case "BigInt":
		if !isStrictSQLInt(value) {
			return fmt.Errorf("%s: %s.%s: @%s on BigInt requires a base-10 integer", schemaPath, tableName, col.name, attr)
		}
		if _, err := strconv.ParseInt(value, 10, 64); err != nil {
			return fmt.Errorf("%s: %s.%s: @%s(%s) is out of BigInt range", schemaPath, tableName, col.name, attr, value)
		}
	case "Float":
		if !isStrictSQLNumber(value) {
			return fmt.Errorf("%s: %s.%s: @%s(%s) is not a valid base-10 Float", schemaPath, tableName, col.name, attr, value)
		}
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return fmt.Errorf("%s: %s.%s: @%s(%s) is not a valid Float", schemaPath, tableName, col.name, attr, value)
		}
	case "Decimal":
		if _, ok := parseRat(value); !ok {
			return fmt.Errorf("%s: %s.%s: @%s(%s) is not a valid Decimal", schemaPath, tableName, col.name, attr, value)
		}
	}
	return nil
}

func validateNumericDefaultAgainstChecks(tableName string, col column, defVal string, hasMin bool, minVal *big.Rat, hasMax bool, maxVal *big.Rat, hasPos, hasNeg, hasNonNeg bool) error {
	r, ok := parseRat(defVal)
	if !ok {
		return fmt.Errorf("%s: %s.%s: @default(%q) is not a valid number", schemaPath, tableName, col.name, defVal)
	}
	zero := big.NewRat(0, 1)
	if hasPos && r.Cmp(zero) <= 0 {
		return fmt.Errorf("%s: %s.%s: @default(%s) violates @positive", schemaPath, tableName, col.name, defVal)
	}
	if hasNeg && r.Cmp(zero) >= 0 {
		return fmt.Errorf("%s: %s.%s: @default(%s) violates @negative", schemaPath, tableName, col.name, defVal)
	}
	if hasNonNeg && r.Cmp(zero) < 0 {
		return fmt.Errorf("%s: %s.%s: @default(%s) violates @nonNegative", schemaPath, tableName, col.name, defVal)
	}
	if hasMin && r.Cmp(minVal) < 0 {
		return fmt.Errorf("%s: %s.%s: @default(%s) violates @min", schemaPath, tableName, col.name, defVal)
	}
	if hasMax && r.Cmp(maxVal) > 0 {
		return fmt.Errorf("%s: %s.%s: @default(%s) violates @max", schemaPath, tableName, col.name, defVal)
	}
	return nil
}

func validateTableChecks(t *table, enums map[string]enumDef) error {
	colMap := make(map[string]column, len(t.columns))
	for _, c := range t.columns {
		colMap[c.name] = c
	}
	seen := make(map[string]bool, len(t.checks))
	for i := range t.checks {
		resolved, err := resolveAndValidateCheckExpr(t.name, t.checks[i].expr, colMap, enums)
		if err != nil {
			return err
		}
		if len(resolved.referencedFields()) == 0 {
			return fmt.Errorf("%s: table %q @@check must reference at least one field", schemaPath, t.name)
		}
		t.checks[i].expr = resolved
		key := resolved.quartzExpr()
		if seen[key] {
			return fmt.Errorf("%s: duplicate @@check(%s) in table %q", schemaPath, key, t.name)
		}
		seen[key] = true
	}
	return nil
}

func resolveAndValidateCheckExpr(tableName string, expr checkExpr, cols map[string]column, enums map[string]enumDef) (checkExpr, error) {
	switch e := expr.(type) {
	case checkLogicExpr:
		left, err := resolveAndValidateCheckExpr(tableName, e.left, cols, enums)
		if err != nil {
			return nil, err
		}
		right, err := resolveAndValidateCheckExpr(tableName, e.right, cols, enums)
		if err != nil {
			return nil, err
		}
		return checkLogicExpr{op: e.op, left: left, right: right}, nil
	case checkCompareExpr:
		left, right := e.left, e.right
		// Resolve enum literals if one side is an enum column and the other is an enum member identifier.
		if left.kind == operandField && right.kind == operandField {
			lCol, lOK := cols[left.value]
			rCol, rOK := cols[right.value]
			if lOK && !rOK && lCol.typ.isEnum && slices.Contains(enums[lCol.typ.name].values, right.value) {
				right.kind = operandEnum
			} else if rOK && !lOK && rCol.typ.isEnum && slices.Contains(enums[rCol.typ.name].values, left.value) {
				left.kind = operandEnum
			}
		}
		if left.kind == operandNull && right.kind == operandNull {
			return nil, fmt.Errorf("%s: table %q @@check cannot compare null with null", schemaPath, tableName)
		}
		if left.kind != operandField && right.kind != operandField {
			return nil, fmt.Errorf("%s: table %q @@check comparison must reference at least one field", schemaPath, tableName)
		}

		// Validate field existence.
		var lCol, rCol column
		var hasLCol, hasRCol bool
		if left.kind == operandField {
			var ok bool
			lCol, ok = cols[left.value]
			if !ok {
				return nil, fmt.Errorf("%s: table %q @@check references unknown field %q", schemaPath, tableName, left.value)
			}
			hasLCol = true
		}
		if right.kind == operandField {
			var ok bool
			rCol, ok = cols[right.value]
			if !ok {
				return nil, fmt.Errorf("%s: table %q @@check references unknown field %q", schemaPath, tableName, right.value)
			}
			hasRCol = true
		}

		ordered := e.op == "<" || e.op == "<=" || e.op == ">" || e.op == ">="
		if left.kind == operandNull || right.kind == operandNull {
			if ordered {
				return nil, fmt.Errorf("%s: table %q @@check cannot use %s with null", schemaPath, tableName, e.op)
			}
			target := lCol
			if !hasLCol {
				target = rCol
			}
			if !target.nullable {
				return nil, fmt.Errorf("%s: table %q @@check compares non-nullable field %q with null", schemaPath, tableName, target.name)
			}
			return checkCompareExpr{op: e.op, left: left, right: right}, nil
		}

		if hasLCol && hasRCol {
			if ordered && (!isOrderableType(lCol.typ) || !isOrderableType(rCol.typ)) {
				return nil, fmt.Errorf("%s: table %q @@check cannot use %s on %s and %s", schemaPath, tableName, e.op, lCol.typ.name, rCol.typ.name)
			}
			if lCol.typ != rCol.typ && !(isNumericType(lCol.typ.name) && isNumericType(rCol.typ.name)) {
				return nil, fmt.Errorf("%s: table %q @@check cannot compare %s (%s) with %s (%s)", schemaPath, tableName, lCol.name, lCol.typ.name, rCol.name, rCol.typ.name)
			}
			return checkCompareExpr{op: e.op, left: left, right: right}, nil
		}

		// One field and one literal.
		col := lCol
		lit := right
		if !hasLCol {
			col = rCol
			lit = left
		}
		if ordered && !isOrderableType(col.typ) {
			return nil, fmt.Errorf("%s: table %q @@check cannot use %s on field %q (%s)", schemaPath, tableName, e.op, col.name, col.typ.name)
		}
		if err := validateCheckLiteral(tableName, col, lit, enums); err != nil {
			return nil, err
		}
		return checkCompareExpr{op: e.op, left: left, right: right}, nil
	default:
		return nil, fmt.Errorf("%s: unsupported @@check expression", schemaPath)
	}
}

func validateCheckLiteral(tableName string, col column, lit checkOperand, enums map[string]enumDef) error {
	switch lit.kind {
	case operandInt:
		if !isNumericType(col.typ.name) {
			return fmt.Errorf("%s: table %q @@check cannot compare %s (%s) with integer %s", schemaPath, tableName, col.name, col.typ.name, lit.value)
		}
		return validateNumericBound(tableName, col, "check", lit.value)
	case operandFloat:
		if col.typ.name != "Float" && col.typ.name != "Decimal" {
			return fmt.Errorf("%s: table %q @@check cannot compare %s (%s) with float %s", schemaPath, tableName, col.name, col.typ.name, lit.value)
		}
		return validateNumericBound(tableName, col, "check", lit.value)
	case operandString:
		switch col.typ.name {
		case "String":
			return nil
		case "Decimal":
			if _, ok := parseRat(lit.value); !ok {
				return fmt.Errorf("%s: table %q @@check invalid Decimal literal %q", schemaPath, tableName, lit.value)
			}
			return nil
		case "UUID":
			if !isValidUUID(lit.value) {
				return fmt.Errorf("%s: table %q @@check invalid UUID literal %q", schemaPath, tableName, lit.value)
			}
			return nil
		case "Json":
			if !json.Valid([]byte(lit.value)) {
				return fmt.Errorf("%s: table %q @@check invalid Json literal %q", schemaPath, tableName, lit.value)
			}
			return nil
		default:
			return fmt.Errorf("%s: table %q @@check cannot compare %s (%s) with string literal", schemaPath, tableName, col.name, col.typ.name)
		}
	case operandBool:
		if col.typ.name != "Boolean" {
			return fmt.Errorf("%s: table %q @@check cannot compare %s (%s) with boolean %s", schemaPath, tableName, col.name, col.typ.name, lit.value)
		}
		return nil
	case operandEnum:
		if !col.typ.isEnum {
			return fmt.Errorf("%s: table %q @@check cannot compare %s (%s) with %q", schemaPath, tableName, col.name, col.typ.name, lit.value)
		}
		if !slices.Contains(enums[col.typ.name].values, lit.value) {
			return fmt.Errorf("%s: table %q @@check value %q is not a member of enum %s", schemaPath, tableName, lit.value, col.typ.name)
		}
		return nil
	default:
		return fmt.Errorf("%s: table %q @@check unsupported literal", schemaPath, tableName)
	}
}

func sortFieldChecks(checks []fieldCheck) {
	rank := make(map[checkKind]int, len(fieldCheckOrder))
	for i, k := range fieldCheckOrder {
		rank[k] = i
	}
	slices.SortStableFunc(checks, func(a, b fieldCheck) int {
		return rank[a.kind] - rank[b.kind]
	})
}

// --- PostgreSQL CHECK expression normalization & reverse-mapping ---

// normalizeCheckSQL normalizes a PostgreSQL CHECK constraint definition (either from
// Quartz or pg_catalog.pg_get_constraintdef) into a canonical string for reliable comparison.
func normalizeCheckSQL(def string) string {
	s := strings.TrimSpace(def)
	if upper := strings.ToUpper(s); strings.HasPrefix(upper, "CHECK") {
		rest := strings.TrimSpace(s[len("CHECK"):])
		if strings.HasPrefix(rest, "(") {
			s = rest
		}
	}
	s = stripOuterParens(s)
	tokens := tokenizePGExpr(s)
	// Strip ::type casts (including multi-word "double precision", "character varying", "timestamp with time zone")
	cleaned := stripPGCastTokens(tokens)
	// Flatten redundant parentheses around simple atoms and expressions.
	expr, ok := parsePGCheckExpr(cleaned)
	if ok {
		return expr.canonical()
	}
	// Fallback canonicalization for arbitrary SQL expressions.
	return strings.Join(cleaned, " ")
}

type pgExpr interface {
	canonical() string
}

type pgLogicExpr struct {
	op    string // "AND" or "OR"
	left  pgExpr
	right pgExpr
}

type pgCompareExpr struct {
	op    string // "=", "<>", "<", "<=", ">", ">=", "~"
	left  pgAtom
	right pgAtom
}

type pgNullExpr struct {
	target pgAtom
	isNull bool
}

type pgAtom struct {
	kind string // "ident", "func", "number", "string", "bool"
	name string // func name or raw value
	arg  string // func arg ident
}

func (e pgLogicExpr) canonical() string {
	l := e.left.canonical()
	r := e.right.canonical()
	if e.op == "AND" {
		if ll, ok := e.left.(pgLogicExpr); ok && ll.op == "OR" {
			l = "(" + l + ")"
		}
		if rr, ok := e.right.(pgLogicExpr); ok && rr.op == "OR" {
			r = "(" + r + ")"
		}
	}
	return l + " " + e.op + " " + r
}

func (e pgCompareExpr) canonical() string {
	return e.left.canonical() + " " + e.op + " " + e.right.canonical()
}

func (e pgNullExpr) canonical() string {
	if e.isNull {
		return e.target.canonical() + " IS NULL"
	}
	return e.target.canonical() + " IS NOT NULL"
}

func (a pgAtom) canonical() string {
	switch a.kind {
	case "func":
		return strings.ToLower(a.name) + "(" + quoteIdentCanon(a.arg) + ")"
	case "ident":
		return quoteIdentCanon(a.name)
	case "number":
		if r, ok := parseRat(a.name); ok {
			return r.RatString()
		}
		return a.name
	case "string":
		return quoteSQLString(a.name)
	case "bool":
		return strings.ToLower(a.name)
	default:
		return a.name
	}
}

func quoteIdentCanon(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

func stripOuterParens(s string) string {
	for {
		s = strings.TrimSpace(s)
		if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
			return s
		}
		depth := 0
		inSingle := false
		inDouble := false
		wrapsWhole := true
		for i := 0; i < len(s); i++ {
			c := s[i]
			if inSingle {
				if c == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i++
					} else {
						inSingle = false
					}
				}
				continue
			}
			if inDouble {
				if c == '"' {
					if i+1 < len(s) && s[i+1] == '"' {
						i++
					} else {
						inDouble = false
					}
				}
				continue
			}
			switch c {
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i < len(s)-1 {
					wrapsWhole = false
				}
			}
		}
		if !wrapsWhole {
			return s
		}
		s = s[1 : len(s)-1]
	}
}

func tokenizePGExpr(s string) []string {
	var tokens []string
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		// Single-quoted SQL string
		if c == '\'' {
			start := i
			i++
			for i < len(s) {
				if s[i] == '\'' {
					i++
					if i < len(s) && s[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			tokens = append(tokens, s[start:i])
			continue
		}
		// Double-quoted SQL identifier
		if c == '"' {
			start := i
			i++
			for i < len(s) {
				if s[i] == '"' {
					i++
					if i < len(s) && s[i] == '"' {
						i++
						continue
					}
					break
				}
				i++
			}
			tokens = append(tokens, s[start:i])
			continue
		}
		// Two-char operators
		if i+1 < len(s) {
			two := s[i : i+2]
			if two == "::" || two == "<=" || two == ">=" || two == "<>" || two == "!=" {
				tokens = append(tokens, two)
				i += 2
				continue
			}
		}
		// Single-char punctuation/operators
		if strings.ContainsRune("(),=<>~+-*/.[]", rune(c)) {
			tokens = append(tokens, string(c))
			i++
			continue
		}
		// Numbers or identifiers
		start := i
		if c >= '0' && c <= '9' {
			for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
				i++
			}
			if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
				exp := i + 1
				if exp < len(s) && (s[exp] == '+' || s[exp] == '-') {
					exp++
				}
				if exp < len(s) && s[exp] >= '0' && s[exp] <= '9' {
					i = exp
					for i < len(s) && s[i] >= '0' && s[i] <= '9' {
						i++
					}
				}
			}
			tokens = append(tokens, s[start:i])
			continue
		}
		for i < len(s) && !strings.ContainsRune(" \t\n\r(),=<>~+-*/:'\"!.[]", rune(s[i])) {
			i++
		}
		if i == start {
			tokens = append(tokens, string(s[i]))
			i++
		} else {
			tokens = append(tokens, s[start:i])
		}
	}
	return tokens
}

func stripPGCastTokens(tokens []string) []string {
	var out []string
	for i := 0; i < len(tokens); i++ {
		if tokens[i] == "::" && i+1 < len(tokens) {
			i++ // skip type name (or schema qualifier)
			castType := strings.ToLower(strings.Trim(tokens[i], `"`))
			// Handle schema-qualified types like ::public."Role" or ::"my_schema"."Role".
			for i+2 < len(tokens) && tokens[i+1] == "." {
				i += 2
				castType = strings.ToLower(strings.Trim(tokens[i], `"`))
			}
			// Handle multi-word PostgreSQL type names and optional type modifiers like numeric(10,2).
			for i+1 < len(tokens) {
				next := strings.ToLower(tokens[i+1])
				if next == "precision" || next == "varying" || next == "with" || next == "without" || next == "time" || next == "zone" {
					castType += " " + next
					i++
					continue
				}
				break
			}
			if i+1 < len(tokens) && tokens[i+1] == "(" {
				depth := 0
				for i+1 < len(tokens) {
					i++
					if tokens[i] == "(" {
						depth++
					} else if tokens[i] == ")" {
						depth--
						if depth == 0 {
							break
						}
					}
				}
			}
			// Handle array suffixes like ::text[]
			for i+2 < len(tokens) && tokens[i+1] == "[" && tokens[i+2] == "]" {
				i += 2
				castType += "[]"
			}
			// If PostgreSQL cast a quoted numeric literal (e.g. '-5.5'::numeric), unquote it to a numeric token.
			if isPGNumericCast(castType) && len(out) > 0 {
				prev := out[len(out)-1]
				if len(prev) >= 2 && prev[0] == '\'' && prev[len(prev)-1] == '\'' {
					unquoted := strings.TrimSpace(strings.ReplaceAll(prev[1:len(prev)-1], "''", "'"))
					if _, ok := parseRat(unquoted); ok {
						if strings.HasPrefix(unquoted, "-") {
							out[len(out)-1] = "-"
							out = append(out, unquoted[1:])
						} else {
							out[len(out)-1] = unquoted
						}
					}
				}
			}
			continue
		}
		out = append(out, tokens[i])
	}
	return out
}

func isPGNumericCast(castType string) bool {
	switch castType {
	case "integer", "int4", "bigint", "int8", "smallint", "int2", "numeric", "decimal", "real", "float4", "double precision", "float8":
		return true
	default:
		return false
	}
}

type pgExprParser struct {
	tokens []string
	pos    int
}

func parsePGCheckExpr(tokens []string) (pgExpr, bool) {
	p := &pgExprParser{tokens: tokens}
	expr, ok := p.parseOr()
	if !ok || p.pos != len(p.tokens) {
		return nil, false
	}
	return expr, true
}

func (p *pgExprParser) peek() string {
	if p.pos >= len(p.tokens) {
		return ""
	}
	return p.tokens[p.pos]
}

func (p *pgExprParser) parseOr() (pgExpr, bool) {
	left, ok := p.parseAnd()
	if !ok {
		return nil, false
	}
	for strings.EqualFold(p.peek(), "OR") {
		p.pos++
		right, ok := p.parseAnd()
		if !ok {
			return nil, false
		}
		left = pgLogicExpr{op: "OR", left: left, right: right}
	}
	return left, true
}

func (p *pgExprParser) parseAnd() (pgExpr, bool) {
	left, ok := p.parseAtomExpr()
	if !ok {
		return nil, false
	}
	for strings.EqualFold(p.peek(), "AND") {
		p.pos++
		right, ok := p.parseAtomExpr()
		if !ok {
			return nil, false
		}
		left = pgLogicExpr{op: "AND", left: left, right: right}
	}
	return left, true
}

func (p *pgExprParser) parseAtomExpr() (pgExpr, bool) {
	if p.peek() == "(" {
		saved := p.pos
		p.pos++
		inner, ok := p.parseOr()
		if ok && p.peek() == ")" {
			p.pos++
			return inner, true
		}
		p.pos = saved
	}
	left, ok := p.parseOperand()
	if !ok {
		return nil, false
	}
	if strings.EqualFold(p.peek(), "IS") {
		p.pos++
		if strings.EqualFold(p.peek(), "NOT") {
			p.pos++
			if strings.EqualFold(p.peek(), "NULL") {
				p.pos++
				return pgNullExpr{target: left, isNull: false}, true
			}
			return nil, false
		}
		if strings.EqualFold(p.peek(), "NULL") {
			p.pos++
			return pgNullExpr{target: left, isNull: true}, true
		}
		return nil, false
	}
	op := p.peek()
	switch op {
	case "=", "<>", "!=", "<", "<=", ">", ">=", "~":
		p.pos++
		if op == "!=" {
			op = "<>"
		}
	default:
		return nil, false
	}
	right, ok := p.parseOperand()
	if !ok {
		return nil, false
	}
	return pgCompareExpr{op: op, left: left, right: right}, true
}

func (p *pgExprParser) parseOperand() (pgAtom, bool) {
	if p.peek() == "(" {
		p.pos++
		inner, ok := p.parseOperand()
		if !ok || p.peek() != ")" {
			return pgAtom{}, false
		}
		p.pos++
		return inner, true
	}
	tok := p.peek()
	if tok == "" {
		return pgAtom{}, false
	}
	if tok == "-" {
		p.pos++
		numTok := p.peek()
		if numTok == "" || numTok[0] < '0' || numTok[0] > '9' {
			return pgAtom{}, false
		}
		p.pos++
		return pgAtom{kind: "number", name: "-" + numTok}, true
	}
	if tok[0] == '\'' && len(tok) >= 2 && tok[len(tok)-1] == '\'' {
		p.pos++
		val := strings.ReplaceAll(tok[1:len(tok)-1], "''", "'")
		return pgAtom{kind: "string", name: val}, true
	}
	if tok[0] == '"' && len(tok) >= 2 && tok[len(tok)-1] == '"' {
		p.pos++
		ident := strings.ReplaceAll(tok[1:len(tok)-1], `""`, `"`)
		return pgAtom{kind: "ident", name: ident}, true
	}
	if tok[0] >= '0' && tok[0] <= '9' {
		p.pos++
		return pgAtom{kind: "number", name: tok}, true
	}
	if strings.EqualFold(tok, "true") || strings.EqualFold(tok, "false") {
		p.pos++
		return pgAtom{kind: "bool", name: strings.ToLower(tok)}, true
	}
	// Function call like char_length(email) or octet_length(avatar)
	if p.pos+3 < len(p.tokens) && p.tokens[p.pos+1] == "(" {
		fn := strings.ToLower(tok)
		p.pos += 2
		arg, ok := p.parseOperand()
		if !ok || arg.kind != "ident" || p.peek() != ")" {
			return pgAtom{}, false
		}
		p.pos++
		return pgAtom{kind: "func", name: fn, arg: arg.name}, true
	}
	// Unquoted identifier
	p.pos++
	return pgAtom{kind: "ident", name: tok}, true
}

// introspectPGCheck maps a PostgreSQL CHECK constraint definition back into either
// a column-level fieldCheck or a table-level tableCheck.
func introspectPGCheck(def string, cols []column, enums map[string]enumDef) (colName string, fc *fieldCheck, tc *tableCheck, ok bool) {
	s := strings.TrimSpace(def)
	if upper := strings.ToUpper(s); strings.HasPrefix(upper, "CHECK") {
		s = strings.TrimSpace(s[len("CHECK"):])
	}
	s = stripOuterParens(s)
	tokens := stripPGCastTokens(tokenizePGExpr(s))
	expr, parsed := parsePGCheckExpr(tokens)
	if !parsed {
		return "", nil, nil, false
	}

	colMap := make(map[string]column, len(cols))
	for _, c := range cols {
		colMap[c.name] = c
	}

	// 1. Try single-column field constraint recognition.
	if cmp, isCmp := expr.(pgCompareExpr); isCmp {
		if cmp.left.kind == "func" && cmp.right.kind == "number" {
			col, exists := colMap[cmp.left.arg]
			if exists {
				if n, err := strconv.ParseInt(cmp.right.name, 10, 64); err == nil && n >= 0 {
					switch {
					case (cmp.left.name == "char_length" || cmp.left.name == "character_length" || cmp.left.name == "length") && col.typ.name == "String":
						if cmp.op == ">=" {
							return col.name, &fieldCheck{kind: checkMinLen, value: strconv.FormatInt(n, 10)}, nil, true
						}
						if cmp.op == "<=" {
							return col.name, &fieldCheck{kind: checkMaxLen, value: strconv.FormatInt(n, 10)}, nil, true
						}
					case cmp.left.name == "octet_length" && col.typ.name == "Bytes":
						if cmp.op == ">=" {
							return col.name, &fieldCheck{kind: checkMinLen, value: strconv.FormatInt(n, 10)}, nil, true
						}
						if cmp.op == "<=" {
							return col.name, &fieldCheck{kind: checkMaxLen, value: strconv.FormatInt(n, 10)}, nil, true
						}
					}
				}
			}
		}
		if cmp.left.kind == "ident" && cmp.right.kind == "string" && cmp.op == "~" {
			if col, exists := colMap[cmp.left.name]; exists && col.typ.name == "String" {
				if _, err := regexp.Compile(cmp.right.name); err == nil {
					return col.name, &fieldCheck{kind: checkPattern, value: cmp.right.name}, nil, true
				}
			}
		}
		if cmp.left.kind == "ident" && cmp.right.kind == "number" {
			if col, exists := colMap[cmp.left.name]; exists && isNumericType(col.typ.name) {
				if r, validRat := parseRat(cmp.right.name); validRat {
					isZero := r.Sign() == 0
					switch cmp.op {
					case ">":
						if isZero {
							return col.name, &fieldCheck{kind: checkPositive}, nil, true
						}
					case "<":
						if isZero {
							return col.name, &fieldCheck{kind: checkNegative}, nil, true
						}
					case ">=":
						if isZero {
							return col.name, &fieldCheck{kind: checkNonNegative}, nil, true
						}
						if err := validateNumericBound("", col, string(checkMin), cmp.right.name); err == nil {
							return col.name, &fieldCheck{kind: checkMin, value: cmp.right.name}, nil, true
						}
					case "<=":
						if err := validateNumericBound("", col, string(checkMax), cmp.right.name); err == nil {
							return col.name, &fieldCheck{kind: checkMax, value: cmp.right.name}, nil, true
						}
					}
				}
			}
		}
	}

	// 2. Fallback: try converting into a table-level @@check(...) expression.
	qExpr, converted := pgExprToQuartzCheck(expr, colMap, enums)
	if !converted {
		return "", nil, nil, false
	}
	resolved, err := resolveAndValidateCheckExpr("", qExpr, colMap, enums)
	if err != nil || len(resolved.referencedFields()) == 0 {
		return "", nil, nil, false
	}
	return "", nil, &tableCheck{expr: resolved}, true
}

func pgExprToQuartzCheck(expr pgExpr, cols map[string]column, enums map[string]enumDef) (checkExpr, bool) {
	switch e := expr.(type) {
	case pgLogicExpr:
		l, ok := pgExprToQuartzCheck(e.left, cols, enums)
		if !ok {
			return nil, false
		}
		r, ok := pgExprToQuartzCheck(e.right, cols, enums)
		if !ok {
			return nil, false
		}
		op := "&&"
		if e.op == "OR" {
			op = "||"
		}
		return checkLogicExpr{op: op, left: l, right: r}, true
	case pgNullExpr:
		if e.target.kind != "ident" {
			return nil, false
		}
		op := "!="
		if e.isNull {
			op = "=="
		}
		return checkCompareExpr{
			op:    op,
			left:  checkOperand{kind: operandField, value: e.target.name},
			right: checkOperand{kind: operandNull},
		}, true
	case pgCompareExpr:
		if e.op == "~" {
			return nil, false
		}
		op := e.op
		if op == "=" {
			op = "=="
		} else if op == "<>" {
			op = "!="
		}
		l, ok := pgAtomToQuartzOperand(e.left, e.right, cols, enums)
		if !ok {
			return nil, false
		}
		r, ok := pgAtomToQuartzOperand(e.right, e.left, cols, enums)
		if !ok {
			return nil, false
		}
		return checkCompareExpr{op: op, left: l, right: r}, true
	default:
		return nil, false
	}
}

func pgAtomToQuartzOperand(atom, peer pgAtom, cols map[string]column, enums map[string]enumDef) (checkOperand, bool) {
	switch atom.kind {
	case "ident":
		return checkOperand{kind: operandField, value: atom.name}, true
	case "number":
		if strings.Contains(atom.name, ".") {
			return checkOperand{kind: operandFloat, value: atom.name}, true
		}
		return checkOperand{kind: operandInt, value: atom.name}, true
	case "bool":
		return checkOperand{kind: operandBool, value: atom.name}, true
	case "string":
		if peer.kind == "ident" {
			if col, ok := cols[peer.name]; ok && col.typ.isEnum {
				if slices.Contains(enums[col.typ.name].values, atom.name) {
					return checkOperand{kind: operandEnum, value: atom.name}, true
				}
			}
		}
		return checkOperand{kind: operandString, value: atom.name}, true
	default:
		return checkOperand{}, false
	}
}
