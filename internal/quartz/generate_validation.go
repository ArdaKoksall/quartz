package quartz

import (
	"fmt"
	"strconv"
	"strings"
)

type clientPattern struct {
	VarName string
	Pattern string
}

type validationCodegen struct {
	hasStringLen bool
	hasFloat     bool
	hasDecimal   bool
	hasJSON      bool
	hasPattern   bool
	hasTableChk  bool
	patterns     []clientPattern
}

func (g *validationCodegen) buildModelValidation(t table, modelName string) (createBody, updateBody string) {
	colMap := make(map[string]column, len(t.columns))
	for _, col := range t.columns {
		colMap[col.name] = col
	}

	var createBuf, updateBuf strings.Builder
	for _, col := range t.columns {
		fieldGoName := goName(col.name)
		// Register pattern vars once per column using collision-free monotonic indices.
		var patVar string
		for _, chk := range col.checks {
			if chk.kind == checkPattern {
				patVar = fmt.Sprintf("quartzPattern%d", len(g.patterns))
				g.hasPattern = true
				g.patterns = append(g.patterns, clientPattern{VarName: patVar, Pattern: chk.value})
			}
		}

		// Create validation for this field.
		if col.typ.isEnum || len(col.checks) > 0 {
			if col.hasDefault() || col.nullable {
				fmt.Fprintf(&createBuf, "if d.%s != nil {\n", fieldGoName)
				g.writeFieldChecks(&createBuf, t.name, col, "*d."+fieldGoName, patVar)
				createBuf.WriteString("}\n")
			} else {
				g.writeFieldChecks(&createBuf, t.name, col, "d."+fieldGoName, patVar)
			}

			// Update validation for this field.
			if col.nullable {
				fmt.Fprintf(&updateBuf, "if d.%s.set && d.%s.value != nil {\n", fieldGoName, fieldGoName)
				g.writeFieldChecks(&updateBuf, t.name, col, "*d."+fieldGoName+".value", patVar)
				updateBuf.WriteString("}\n")
			} else {
				fmt.Fprintf(&updateBuf, "if d.%s != nil {\n", fieldGoName)
				g.writeFieldChecks(&updateBuf, t.name, col, "*d."+fieldGoName, patVar)
				updateBuf.WriteString("}\n")
			}
		}
	}

	// Table-level @@check(...) validation.
	for i, chk := range t.checks {
		g.hasTableChk = true
		g.writeTableCheck(&createBuf, t, colMap, chk, i, false)
		g.writeTableCheck(&updateBuf, t, colMap, chk, i, true)
	}

	return createBuf.String(), updateBuf.String()
}

func (g *validationCodegen) writeFieldChecks(b *strings.Builder, tableName string, col column, valExpr, patVar string) {
	constraintBase := func(kind checkKind) string {
		return strconv.Quote(checkConstraintName(tableName, col.name, kind))
	}
	if col.typ.isEnum {
		fmt.Fprintf(b, "if !(%s).Valid() {\n", valExpr)
		fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Rule: \"enum\", Message: fmt.Sprintf(\"%s.%s: invalid %s value %%q\", %s)}\n",
			tableName, col.name, tableName, col.name, col.typ.name, valExpr)
		b.WriteString("}\n")
	}

	checks := append([]fieldCheck(nil), col.checks...)
	sortFieldChecks(checks)
	for _, chk := range checks {
		switch chk.kind {
		case checkMinLen:
			if col.typ.name == "String" {
				g.hasStringLen = true
				fmt.Fprintf(b, "if n := utf8.RuneCountInString(%s); n < %s {\n", valExpr, chk.value)
				fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %s, Rule: \"minLen\", Message: fmt.Sprintf(\"%s.%s: length %%d is less than minimum %s\", n)}\n",
					tableName, col.name, constraintBase(chk.kind), tableName, col.name, chk.value)
				b.WriteString("}\n")
			} else if col.typ.name == "Bytes" {
				fmt.Fprintf(b, "if n := len(%s); n < %s {\n", valExpr, chk.value)
				fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %s, Rule: \"minLen\", Message: fmt.Sprintf(\"%s.%s: byte length %%d is less than minimum %s\", n)}\n",
					tableName, col.name, constraintBase(chk.kind), tableName, col.name, chk.value)
				b.WriteString("}\n")
			}
		case checkMaxLen:
			if col.typ.name == "String" {
				g.hasStringLen = true
				fmt.Fprintf(b, "if n := utf8.RuneCountInString(%s); n > %s {\n", valExpr, chk.value)
				fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %s, Rule: \"maxLen\", Message: fmt.Sprintf(\"%s.%s: length %%d exceeds maximum %s\", n)}\n",
					tableName, col.name, constraintBase(chk.kind), tableName, col.name, chk.value)
				b.WriteString("}\n")
			} else if col.typ.name == "Bytes" {
				fmt.Fprintf(b, "if n := len(%s); n > %s {\n", valExpr, chk.value)
				fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %s, Rule: \"maxLen\", Message: fmt.Sprintf(\"%s.%s: byte length %%d exceeds maximum %s\", n)}\n",
					tableName, col.name, constraintBase(chk.kind), tableName, col.name, chk.value)
				b.WriteString("}\n")
			}
		case checkPattern:
			fmt.Fprintf(b, "if !%s.MatchString(%s) {\n", patVar, valExpr)
			fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %s, Rule: \"pattern\", Message: %q}\n",
				tableName, col.name, constraintBase(chk.kind), fmt.Sprintf("%s.%s: value does not match pattern %s", tableName, col.name, chk.value))
			b.WriteString("}\n")
		case checkPositive, checkNegative, checkNonNegative, checkMin, checkMax:
			g.writeNumericFieldCheck(b, tableName, col, valExpr, chk)
		}
	}
}

func (g *validationCodegen) writeNumericFieldCheck(b *strings.Builder, tableName string, col column, valExpr string, chk fieldCheck) {
	constraintName := checkConstraintName(tableName, col.name, chk.kind)
	var failCond, decOp, msgFmt string
	bound := chk.value
	switch chk.kind {
	case checkPositive:
		bound = "0"
		failCond = "<= 0"
		decOp = "<= 0"
		msgFmt = fmt.Sprintf("%s.%s: value %%v must be positive (> 0)", tableName, col.name)
	case checkNegative:
		bound = "0"
		failCond = ">= 0"
		decOp = ">= 0"
		msgFmt = fmt.Sprintf("%s.%s: value %%v must be negative (< 0)", tableName, col.name)
	case checkNonNegative:
		bound = "0"
		failCond = "< 0"
		decOp = "< 0"
		msgFmt = fmt.Sprintf("%s.%s: value %%v must be non-negative (>= 0)", tableName, col.name)
	case checkMin:
		failCond = "< " + bound
		decOp = "< 0"
		msgFmt = fmt.Sprintf("%s.%s: value %%v is less than minimum %s", tableName, col.name, bound)
	case checkMax:
		failCond = "> " + bound
		decOp = "> 0"
		msgFmt = fmt.Sprintf("%s.%s: value %%v exceeds maximum %s", tableName, col.name, bound)
	}

	switch col.typ.name {
	case "Int", "BigInt":
		fmt.Fprintf(b, "if v := %s; v %s {\n", valExpr, failCond)
		fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %q, Rule: %q, Message: fmt.Sprintf(%q, v)}\n",
			tableName, col.name, constraintName, string(chk.kind), msgFmt)
		b.WriteString("}\n")
	case "Float":
		g.hasFloat = true
		fmt.Fprintf(b, "if v := %s; math.IsNaN(v) || v %s {\n", valExpr, failCond)
		fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %q, Rule: %q, Message: fmt.Sprintf(%q, v)}\n",
			tableName, col.name, constraintName, string(chk.kind), msgFmt)
		b.WriteString("}\n")
	case "Decimal":
		g.hasDecimal = true
		fmt.Fprintf(b, "if cmp, err := compareDecimal(%s, %q); err != nil {\n", valExpr, bound)
		fmt.Fprintf(b, "\treturn &Error{Code: CodeInvalidInput, Table: %q, Field: %q, Message: fmt.Sprintf(\"%s.%s: invalid decimal %%q\", %s), Err: err}\n",
			tableName, col.name, tableName, col.name, valExpr)
		fmt.Fprintf(b, "} else if cmp %s {\n", decOp)
		fmt.Fprintf(b, "\treturn &Error{Code: CodeValidation, Table: %q, Field: %q, Constraint: %q, Rule: %q, Message: fmt.Sprintf(%q, %s)}\n",
			tableName, col.name, constraintName, string(chk.kind), msgFmt, valExpr)
		b.WriteString("}\n")
	}
}

func (g *validationCodegen) writeTableCheck(b *strings.Builder, t table, cols map[string]column, chk tableCheck, idx int, isUpdate bool) {
	fields := chk.expr.referencedFields()
	var guards []string
	for _, f := range fields {
		col := cols[f]
		fn := goName(f)
		if isUpdate {
			if col.nullable {
				guards = append(guards, "d."+fn+".set")
			} else {
				guards = append(guards, "d."+fn+" != nil")
			}
		} else {
			// On Create, if a field has a default and is omitted (nil), PostgreSQL fills it in; skip Go check.
			if col.hasDefault() {
				guards = append(guards, "d."+fn+" != nil")
			}
		}
	}

	if len(guards) > 0 {
		fmt.Fprintf(b, "if %s {\n", strings.Join(guards, " && "))
	} else {
		b.WriteString("{\n")
	}
	resVar := fmt.Sprintf("chk%d", idx)
	errVar := fmt.Sprintf("chkErr%d", idx)
	fmt.Fprintf(b, "\t%s, %s := %s\n", resVar, errVar, g.emitCheckExprGo(chk.expr, cols, isUpdate))
	fmt.Fprintf(b, "\tif %s != nil {\n", errVar)
	fmt.Fprintf(b, "\t\treturn &Error{Code: CodeInvalidInput, Table: %q, Constraint: %q, Message: fmt.Sprintf(\"%s: invalid value for check (%s): %%v\", %s), Err: %s}\n",
		t.name, tableCheckConstraintName(t.name, chk), t.name, chk.expr.quartzExpr(), errVar, errVar)
	b.WriteString("\t}\n")
	fmt.Fprintf(b, "\tif %s == triFalse {\n", resVar)
	fmt.Fprintf(b, "\t\treturn &Error{Code: CodeValidation, Table: %q, Constraint: %q, Rule: \"check\", Message: %q}\n",
		t.name, tableCheckConstraintName(t.name, chk), fmt.Sprintf("%s: check constraint failed: %s", t.name, chk.expr.quartzExpr()))
	b.WriteString("\t}\n")
	b.WriteString("}\n")
}

func (g *validationCodegen) emitCheckExprGo(expr checkExpr, cols map[string]column, isUpdate bool) string {
	switch e := expr.(type) {
	case checkLogicExpr:
		fn := "triAnd"
		if e.op == "||" {
			fn = "triOr"
		}
		return fmt.Sprintf("func() (triBool, error) { l, err := %s; if err != nil { return triFalse, err }; r, err := %s; if err != nil { return triFalse, err }; return %s(l, r), nil }()",
			g.emitCheckExprGo(e.left, cols, isUpdate),
			g.emitCheckExprGo(e.right, cols, isUpdate),
			fn)
	case checkCompareExpr:
		return g.emitCompareGo(e, cols, isUpdate)
	default:
		return "func() (triBool, error) { return triTrue, nil }()"
	}
}

func fieldGoAccessor(col column, isUpdate bool) (valExpr string, isNilExpr string) {
	fn := goName(col.name)
	if isUpdate {
		if col.nullable {
			return "*d." + fn + ".value", "d." + fn + ".value == nil"
		}
		return "*d." + fn, ""
	}
	if col.nullable {
		return "*d." + fn, "d." + fn + " == nil"
	}
	if col.hasDefault() {
		return "*d." + fn, ""
	}
	return "d." + fn, ""
}

func (g *validationCodegen) emitCompareGo(e checkCompareExpr, cols map[string]column, isUpdate bool) string {
	// Handle null comparisons.
	if e.left.kind == operandNull || e.right.kind == operandNull {
		fieldOp := e.left
		if fieldOp.kind == operandNull {
			fieldOp = e.right
		}
		col := cols[fieldOp.value]
		_, isNilExpr := fieldGoAccessor(col, isUpdate)
		if isNilExpr == "" {
			if e.op == "==" {
				return "func() (triBool, error) { return triFalse, nil }()"
			}
			return "func() (triBool, error) { return triTrue, nil }()"
		}
		if e.op == "==" {
			return fmt.Sprintf("func() (triBool, error) { if %s { return triTrue, nil }; return triFalse, nil }()", isNilExpr)
		}
		return fmt.Sprintf("func() (triBool, error) { if %s { return triFalse, nil }; return triTrue, nil }()", isNilExpr)
	}

	var b strings.Builder
	b.WriteString("func() (triBool, error) {\n")

	// Null guards: if either operand is NULL in a non-IS-NULL comparison, SQL evaluates to UNKNOWN (triNull).
	var lCol, rCol column
	var hasL, hasR bool
	if e.left.kind == operandField {
		lCol = cols[e.left.value]
		hasL = true
		if _, nilExpr := fieldGoAccessor(lCol, isUpdate); nilExpr != "" {
			fmt.Fprintf(&b, "\tif %s { return triNull, nil }\n", nilExpr)
		}
	}
	if e.right.kind == operandField {
		rCol = cols[e.right.value]
		hasR = true
		if _, nilExpr := fieldGoAccessor(rCol, isUpdate); nilExpr != "" {
			fmt.Fprintf(&b, "\tif %s { return triNull, nil }\n", nilExpr)
		}
	}

	// Determine common comparison domain.
	domain := comparisonDomain(hasL, lCol, hasR, rCol)
	switch domain {
	case "Decimal":
		g.hasDecimal = true
		lStr := g.operandAsDecimalString(e.left, lCol, isUpdate)
		rStr := g.operandAsDecimalString(e.right, rCol, isUpdate)
		fmt.Fprintf(&b, "\tcmp, err := compareDecimal(%s, %s)\n", lStr, rStr)
		b.WriteString("\tif err != nil { return triFalse, err }\n")
		fmt.Fprintf(&b, "\tif cmp %s 0 { return triTrue, nil }\n\treturn triFalse, nil\n", e.op)
	case "Float":
		g.hasFloat = true
		lExpr := g.operandAsFloat(e.left, lCol, isUpdate)
		rExpr := g.operandAsFloat(e.right, rCol, isUpdate)
		fmt.Fprintf(&b, "\tl, r := %s, %s\n", lExpr, rExpr)
		b.WriteString("\tif math.IsNaN(l) || math.IsNaN(r) { return triFalse, nil }\n")
		fmt.Fprintf(&b, "\tif l %s r { return triTrue, nil }\n\treturn triFalse, nil\n", e.op)
	case "BigInt":
		lExpr := operandAsInt64(e.left, lCol, isUpdate)
		rExpr := operandAsInt64(e.right, rCol, isUpdate)
		fmt.Fprintf(&b, "\tif %s %s %s { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, e.op, rExpr)
	case "Int":
		lExpr := operandAsInt32(e.left, lCol, isUpdate)
		rExpr := operandAsInt32(e.right, rCol, isUpdate)
		fmt.Fprintf(&b, "\tif %s %s %s { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, e.op, rExpr)
	case "DateTime":
		lExpr, _ := fieldGoAccessor(lCol, isUpdate)
		rExpr, _ := fieldGoAccessor(rCol, isUpdate)
		var cond string
		switch e.op {
		case "==":
			cond = fmt.Sprintf("(%s).Equal(%s)", lExpr, rExpr)
		case "!=":
			cond = fmt.Sprintf("!(%s).Equal(%s)", lExpr, rExpr)
		case "<":
			cond = fmt.Sprintf("(%s).Before(%s)", lExpr, rExpr)
		case "<=":
			cond = fmt.Sprintf("!(%s).After(%s)", lExpr, rExpr)
		case ">":
			cond = fmt.Sprintf("(%s).After(%s)", lExpr, rExpr)
		case ">=":
			cond = fmt.Sprintf("!(%s).Before(%s)", lExpr, rExpr)
		}
		fmt.Fprintf(&b, "\tif %s { return triTrue, nil }\n\treturn triFalse, nil\n", cond)
	case "Bytes":
		lExpr := operandAsString(e.left, lCol, isUpdate, true)
		rExpr := operandAsString(e.right, rCol, isUpdate, true)
		fmt.Fprintf(&b, "\tif %s %s %s { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, e.op, rExpr)
	case "Enum":
		enumCol := lCol
		if !hasL {
			enumCol = rCol
		}
		lExpr := operandAsEnum(e.left, enumCol, isUpdate)
		rExpr := operandAsEnum(e.right, enumCol, isUpdate)
		fmt.Fprintf(&b, "\tif %s %s %s { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, e.op, rExpr)
	case "Boolean":
		lExpr := operandAsBool(e.left, lCol, isUpdate)
		rExpr := operandAsBool(e.right, rCol, isUpdate)
		fmt.Fprintf(&b, "\tif %s %s %s { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, e.op, rExpr)
	case "UUID":
		lExpr := operandAsString(e.left, lCol, isUpdate, false)
		rExpr := operandAsString(e.right, rCol, isUpdate, false)
		if e.op == "==" {
			fmt.Fprintf(&b, "\tif strings.EqualFold(%s, %s) { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, rExpr)
		} else {
			fmt.Fprintf(&b, "\tif !strings.EqualFold(%s, %s) { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, rExpr)
		}
	case "Json":
		g.hasJSON = true
		lExpr := operandAsString(e.left, lCol, isUpdate, false)
		rExpr := operandAsString(e.right, rCol, isUpdate, false)
		fmt.Fprintf(&b, "\teq, err := compareJSONEqual(%s, %s)\n", lExpr, rExpr)
		b.WriteString("\tif err != nil { return triFalse, err }\n")
		if e.op == "==" {
			b.WriteString("\tif eq { return triTrue, nil }\n\treturn triFalse, nil\n")
		} else {
			b.WriteString("\tif !eq { return triTrue, nil }\n\treturn triFalse, nil\n")
		}
	default: // String
		lExpr := operandAsString(e.left, lCol, isUpdate, false)
		rExpr := operandAsString(e.right, rCol, isUpdate, false)
		fmt.Fprintf(&b, "\tif %s %s %s { return triTrue, nil }\n\treturn triFalse, nil\n", lExpr, e.op, rExpr)
	}
	b.WriteString("}()")
	return b.String()
}

func comparisonDomain(hasL bool, lCol column, hasR bool, rCol column) string {
	var names []string
	var isEnum bool
	if hasL {
		names = append(names, lCol.typ.name)
		isEnum = isEnum || lCol.typ.isEnum
	}
	if hasR {
		names = append(names, rCol.typ.name)
		isEnum = isEnum || rCol.typ.isEnum
	}
	if isEnum {
		return "Enum"
	}
	for _, n := range names {
		if n == "Decimal" {
			return "Decimal"
		}
	}
	for _, n := range names {
		if n == "Float" {
			return "Float"
		}
	}
	for _, n := range names {
		if n == "BigInt" {
			return "BigInt"
		}
	}
	if len(names) > 0 {
		return names[0]
	}
	return "String"
}

func (g *validationCodegen) operandAsDecimalString(op checkOperand, col column, isUpdate bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(col, isUpdate)
		switch col.typ.name {
		case "Decimal":
			return val
		case "Int":
			return fmt.Sprintf("strconv.FormatInt(int64(%s), 10)", val)
		case "BigInt":
			return fmt.Sprintf("strconv.FormatInt(%s, 10)", val)
		case "Float":
			return fmt.Sprintf("strconv.FormatFloat(%s, 'g', -1, 64)", val)
		}
	}
	return strconv.Quote(op.value)
}

func (g *validationCodegen) operandAsFloat(op checkOperand, col column, isUpdate bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(col, isUpdate)
		if col.typ.name == "Float" {
			return val
		}
		return fmt.Sprintf("float64(%s)", val)
	}
	return fmt.Sprintf("float64(%s)", op.value)
}

func operandAsInt64(op checkOperand, col column, isUpdate bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(col, isUpdate)
		if col.typ.name == "BigInt" {
			return val
		}
		return fmt.Sprintf("int64(%s)", val)
	}
	return fmt.Sprintf("int64(%s)", op.value)
}

func operandAsInt32(op checkOperand, col column, isUpdate bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(col, isUpdate)
		return val
	}
	return fmt.Sprintf("int32(%s)", op.value)
}

func operandAsBool(op checkOperand, col column, isUpdate bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(col, isUpdate)
		return val
	}
	return op.value
}

func operandAsEnum(op checkOperand, enumCol column, isUpdate bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(enumCol, isUpdate)
		return val
	}
	return fmt.Sprintf("%s(%s)", enumCol.typ.goType, strconv.Quote(op.value))
}

func operandAsString(op checkOperand, col column, isUpdate bool, bytesToStr bool) string {
	if op.kind == operandField {
		val, _ := fieldGoAccessor(col, isUpdate)
		if bytesToStr || col.typ.name == "Json" {
			return fmt.Sprintf("string(%s)", val)
		}
		return val
	}
	return strconv.Quote(op.value)
}
