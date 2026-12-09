package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type sourcePos struct {
	Offset int
	Line   int
	Column int
}

type locatedError struct {
	Code    error
	Path    string
	Pos     sourcePos
	Message string
}

func (e *locatedError) Error() string {
	location := fmt.Sprintf("%d:%d", e.Pos.Line, e.Pos.Column)
	if e.Path != "" {
		return fmt.Sprintf("%s at %s (%s): %s", e.Code.Error(), e.Path, location, e.Message)
	}
	return fmt.Sprintf("%s at %s: %s", e.Code.Error(), location, e.Message)
}

func (e *locatedError) Unwrap() error { return e.Code }

type tokenKind int

const (
	tokenEOF tokenKind = iota
	tokenName
	tokenNumber
	tokenString
	tokenPunct
)

type token struct {
	kind tokenKind
	text string
	pos  sourcePos
}

type graphqlLexer struct {
	src    string
	pos    int
	line   int
	column int
	tokens []token
}

func lexGraphQL(src string) ([]token, error) {
	lexer := &graphqlLexer{src: src, line: 1, column: 1}
	for lexer.pos < len(src) {
		current := src[lexer.pos]
		switch {
		case current == '\n':
			lexer.advance()
		case current == ' ' || current == '\t' || current == '\r':
			lexer.advance()
		case current == '#':
			for lexer.pos < len(src) && src[lexer.pos] != '\n' {
				lexer.advance()
			}
		case strings.HasPrefix(src[lexer.pos:], "..."):
			pos := lexer.currentPos()
			lexer.advance()
			lexer.advance()
			lexer.advance()
			lexer.addToken(tokenPunct, "...", pos)
		case isGraphQLPunct(current):
			pos := lexer.currentPos()
			text := string(current)
			lexer.advance()
			lexer.addToken(tokenPunct, text, pos)
		case current == '"':
			if err := lexer.lexString(); err != nil {
				return nil, err
			}
		case isNameStart(current):
			lexer.lexName()
		case isNumberStart(src, lexer.pos):
			lexer.lexNumber()
		default:
			return nil, &locatedError{
				Code:    ErrInvalidQuery,
				Pos:     lexer.currentPos(),
				Message: fmt.Sprintf("unexpected character %q", current),
			}
		}
	}
	lexer.tokens = append(lexer.tokens, token{kind: tokenEOF, pos: lexer.currentPos()})
	return lexer.tokens, nil
}

func (l *graphqlLexer) currentPos() sourcePos {
	return sourcePos{Offset: l.pos, Line: l.line, Column: l.column}
}

func (l *graphqlLexer) advance() byte {
	current := l.src[l.pos]
	l.pos++
	if current == '\n' {
		l.line++
		l.column = 1
	} else {
		l.column++
	}
	return current
}

func (l *graphqlLexer) addToken(kind tokenKind, text string, pos sourcePos) {
	l.tokens = append(l.tokens, token{kind: kind, text: text, pos: pos})
}

func isGraphQLPunct(value byte) bool {
	switch value {
	case '{', '}', '(', ')', '[', ']', ':', ',', '=', '@', '$', '!':
		return true
	default:
		return false
	}
}

func isNameStart(value byte) bool {
	return value == '_' || (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z')
}

func isNamePart(value byte) bool {
	return isNameStart(value) || (value >= '0' && value <= '9')
}

func isNumberStart(src string, pos int) bool {
	if pos >= len(src) {
		return false
	}
	if src[pos] >= '0' && src[pos] <= '9' {
		return true
	}
	return src[pos] == '-' && pos+1 < len(src) && src[pos+1] >= '0' && src[pos+1] <= '9'
}

func (l *graphqlLexer) lexName() {
	pos := l.currentPos()
	start := l.pos
	for l.pos < len(l.src) && isNamePart(l.src[l.pos]) {
		l.advance()
	}
	l.addToken(tokenName, l.src[start:l.pos], pos)
}

func (l *graphqlLexer) lexNumber() {
	pos := l.currentPos()
	start := l.pos
	if l.src[l.pos] == '-' {
		l.advance()
	}
	for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
		l.advance()
	}
	if l.pos+1 < len(l.src) && l.src[l.pos] == '.' && l.src[l.pos+1] >= '0' && l.src[l.pos+1] <= '9' {
		l.advance()
		for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
			l.advance()
		}
	}
	if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		l.advance()
		if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
			l.advance()
		}
		for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
			l.advance()
		}
	}
	l.addToken(tokenNumber, l.src[start:l.pos], pos)
}

func (l *graphqlLexer) lexString() error {
	pos := l.currentPos()
	start := l.pos
	if strings.HasPrefix(l.src[l.pos:], `"""`) {
		l.advance()
		l.advance()
		l.advance()
		for l.pos < len(l.src) && !strings.HasPrefix(l.src[l.pos:], `"""`) {
			l.advance()
		}
		if l.pos >= len(l.src) {
			return &locatedError{Code: ErrInvalidQuery, Pos: pos, Message: "unterminated block string"}
		}
		l.advance()
		l.advance()
		l.advance()
		l.addToken(tokenString, l.src[start:l.pos], pos)
		return nil
	}

	l.advance()
	for l.pos < len(l.src) {
		current := l.src[l.pos]
		if current == '"' {
			l.advance()
			l.addToken(tokenString, l.src[start:l.pos], pos)
			return nil
		}
		if current == '\n' {
			return &locatedError{Code: ErrInvalidQuery, Pos: pos, Message: "unterminated string"}
		}
		if current == '\\' {
			l.advance()
			if l.pos < len(l.src) {
				l.advance()
			}
			continue
		}
		l.advance()
	}
	return &locatedError{Code: ErrInvalidQuery, Pos: pos, Message: "unterminated string"}
}

type valueKind int

const (
	valueVariable valueKind = iota
	valueInt
	valueFloat
	valueString
	valueBool
	valueNull
	valueEnum
	valueList
	valueObject
)

type valueNode struct {
	Kind   valueKind
	Pos    sourcePos
	Raw    string
	Int    int64
	Float  float64
	Str    string
	Bool   bool
	Name   string
	Items  []*valueNode
	Fields []objectField
}

type objectField struct {
	Name  string
	Pos   sourcePos
	Value *valueNode
}

type argument struct {
	Name  string
	Pos   sourcePos
	Value *valueNode
}

type directive struct {
	Name string
	Pos  sourcePos
	Args []*argument
}

type selection interface{ isSelection() }

type fieldNode struct {
	Alias        string
	AliasPos     sourcePos
	Name         string
	NamePos      sourcePos
	Args         []*argument
	Directives   []*directive
	SelectionSet []selection
}

func (*fieldNode) isSelection() {}

type spreadNode struct {
	Name       string
	NamePos    sourcePos
	Pos        sourcePos
	Directives []*directive
}

func (*spreadNode) isSelection() {}

type inlineFragment struct {
	TypeName     string
	TypePos      sourcePos
	Directives   []*directive
	SelectionSet []selection
}

func (*inlineFragment) isSelection() {}

type variableDef struct {
	Name    string
	Pos     sourcePos
	Type    string
	Default *valueNode
}

type operationNode struct {
	Kind       string
	Name       string
	Pos        sourcePos
	NamePos    sourcePos
	Variables  []*variableDef
	Directives []*directive
	Selections []selection
}

type fragmentNode struct {
	Name         string
	NamePos      sourcePos
	TypeName     string
	TypePos      sourcePos
	Directives   []*directive
	SelectionSet []selection
}

type documentAST struct {
	Operations []*operationNode
	Fragments  []*fragmentNode
	Spreads    []*spreadNode
}

type graphqlParser struct {
	tokens  []token
	index   int
	spreads []*spreadNode
}

func parseGraphQLDocument(query string) (*documentAST, error) {
	tokens, err := lexGraphQL(query)
	if err != nil {
		return nil, err
	}
	parser := &graphqlParser{tokens: tokens}
	document := &documentAST{}
	fragmentNames := make(map[string]sourcePos)

	for parser.peek().kind != tokenEOF {
		current := parser.peek()
		switch {
		case current.kind == tokenName && current.text == "fragment":
			fragment, err := parser.parseFragment()
			if err != nil {
				return nil, err
			}
			if previous, exists := fragmentNames[fragment.Name]; exists {
				return nil, parser.errorf(fragment.NamePos, "duplicate fragment %q (first declared at %d:%d)", fragment.Name, previous.Line, previous.Column)
			}
			fragmentNames[fragment.Name] = fragment.NamePos
			document.Fragments = append(document.Fragments, fragment)
		case current.kind == tokenPunct && current.text == "{":
			operation, err := parser.parseOperation()
			if err != nil {
				return nil, err
			}
			document.Operations = append(document.Operations, operation)
		case current.kind == tokenName && isOperationKeyword(current.text):
			operation, err := parser.parseOperation()
			if err != nil {
				return nil, err
			}
			document.Operations = append(document.Operations, operation)
		default:
			return nil, parser.errorf(current.pos, "unexpected token %q", current.text)
		}
	}
	document.Spreads = parser.spreads
	return document, nil
}

func isOperationKeyword(name string) bool {
	return name == "query" || name == "mutation" || name == "subscription"
}

func (p *graphqlParser) peek() token {
	if p.index >= len(p.tokens) {
		return token{kind: tokenEOF}
	}
	return p.tokens[p.index]
}

func (p *graphqlParser) next() token {
	current := p.peek()
	if p.index < len(p.tokens) {
		p.index++
	}
	return current
}

func (p *graphqlParser) atPunct(value string) bool {
	current := p.peek()
	return current.kind == tokenPunct && current.text == value
}

func (p *graphqlParser) consumePunct(value string) error {
	current := p.peek()
	if !p.atPunct(value) {
		return p.errorf(current.pos, "expected %q but found %q", value, current.text)
	}
	p.next()
	return nil
}

func (p *graphqlParser) consumeName() (token, error) {
	current := p.peek()
	if current.kind != tokenName {
		return token{}, p.errorf(current.pos, "expected a name but found %q", current.text)
	}
	p.next()
	return current, nil
}

func (p *graphqlParser) errorf(pos sourcePos, format string, args ...any) error {
	return &locatedError{Code: ErrInvalidQuery, Pos: pos, Message: fmt.Sprintf(format, args...)}
}

func (p *graphqlParser) parseOperation() (*operationNode, error) {
	operation := &operationNode{Kind: "query", Pos: p.peek().pos}
	if p.peek().kind == tokenName && isOperationKeyword(p.peek().text) {
		keyword := p.next()
		operation.Kind = keyword.text
		operation.Pos = keyword.pos
	}
	if p.peek().kind == tokenName && !p.atPunct("(") && !p.atPunct("{") {
		name, err := p.consumeName()
		if err != nil {
			return nil, err
		}
		operation.Name = name.text
		operation.NamePos = name.pos
	}
	if p.atPunct("(") {
		variables, err := p.parseVariableDefinitions()
		if err != nil {
			return nil, err
		}
		operation.Variables = variables
	}
	directives, err := p.parseDirectives()
	if err != nil {
		return nil, err
	}
	operation.Directives = directives
	selections, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	operation.Selections = selections
	return operation, nil
}

func (p *graphqlParser) parseVariableDefinitions() ([]*variableDef, error) {
	if err := p.consumePunct("("); err != nil {
		return nil, err
	}
	var definitions []*variableDef
	for !p.atPunct(")") && p.peek().kind != tokenEOF {
		if err := p.consumePunct("$"); err != nil {
			return nil, err
		}
		name, err := p.consumeName()
		if err != nil {
			return nil, err
		}
		definition := &variableDef{Name: name.text, Pos: name.pos}
		if p.atPunct(":") {
			p.next()
			typeName, err := p.parseType()
			if err != nil {
				return nil, err
			}
			definition.Type = typeName
		}
		if p.atPunct("=") {
			p.next()
			defaultValue, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			definition.Default = defaultValue
		}
		definitions = append(definitions, definition)
		if p.atPunct(",") {
			p.next()
		}
	}
	if err := p.consumePunct(")"); err != nil {
		return nil, err
	}
	return definitions, nil
}

func (p *graphqlParser) parseType() (string, error) {
	if p.atPunct("[") {
		p.next()
		inner, err := p.parseType()
		if err != nil {
			return "", err
		}
		if err := p.consumePunct("]"); err != nil {
			return "", err
		}
		result := "[" + inner + "]"
		if p.atPunct("!") {
			p.next()
			result += "!"
		}
		return result, nil
	}
	name, err := p.consumeName()
	if err != nil {
		return "", err
	}
	result := name.text
	if p.atPunct("!") {
		p.next()
		result += "!"
	}
	return result, nil
}

func (p *graphqlParser) parseFragment() (*fragmentNode, error) {
	p.next()
	name, err := p.consumeName()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokenName || p.peek().text != "on" {
		return nil, p.errorf(p.peek().pos, "fragment %q requires an `on Type` condition", name.text)
	}
	p.next()
	typeName, err := p.consumeName()
	if err != nil {
		return nil, err
	}
	directives, err := p.parseDirectives()
	if err != nil {
		return nil, err
	}
	selections, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	return &fragmentNode{
		Name:         name.text,
		NamePos:      name.pos,
		TypeName:     typeName.text,
		TypePos:      typeName.pos,
		Directives:   directives,
		SelectionSet: selections,
	}, nil
}

func (p *graphqlParser) parseSelectionSet() ([]selection, error) {
	if err := p.consumePunct("{"); err != nil {
		return nil, err
	}
	var selections []selection
	for !p.atPunct("}") && p.peek().kind != tokenEOF {
		if p.atPunct("...") {
			ellipsis := p.next()
			if p.peek().kind == tokenName && p.peek().text == "on" {
				p.next()
				typeName, err := p.consumeName()
				if err != nil {
					return nil, err
				}
				directives, err := p.parseDirectives()
				if err != nil {
					return nil, err
				}
				set, err := p.parseSelectionSet()
				if err != nil {
					return nil, err
				}
				selections = append(selections, &inlineFragment{TypeName: typeName.text, TypePos: typeName.pos, Directives: directives, SelectionSet: set})
			} else if p.atPunct("{") {
				directives, err := p.parseDirectives()
				if err != nil {
					return nil, err
				}
				set, err := p.parseSelectionSet()
				if err != nil {
					return nil, err
				}
				selections = append(selections, &inlineFragment{Directives: directives, SelectionSet: set})
			} else if p.peek().kind == tokenName {
				name, err := p.consumeName()
				if err != nil {
					return nil, err
				}
				directives, err := p.parseDirectives()
				if err != nil {
					return nil, err
				}
				spread := &spreadNode{Name: name.text, NamePos: name.pos, Pos: ellipsis.pos, Directives: directives}
				p.spreads = append(p.spreads, spread)
				selections = append(selections, spread)
			} else {
				return nil, p.errorf(p.peek().pos, "expected a fragment spread or selection")
			}
		} else if p.peek().kind == tokenName {
			field, err := p.parseField()
			if err != nil {
				return nil, err
			}
			selections = append(selections, field)
		} else {
			return nil, p.errorf(p.peek().pos, "unexpected token %q in selection set", p.peek().text)
		}
		if p.atPunct(",") {
			p.next()
		}
	}
	if err := p.consumePunct("}"); err != nil {
		return nil, err
	}
	return selections, nil
}

func (p *graphqlParser) parseField() (*fieldNode, error) {
	name, err := p.consumeName()
	if err != nil {
		return nil, err
	}
	field := &fieldNode{Name: name.text, NamePos: name.pos}
	if p.atPunct(":") {
		p.next()
		field.Alias = name.text
		field.AliasPos = name.pos
		realName, err := p.consumeName()
		if err != nil {
			return nil, err
		}
		field.Name = realName.text
		field.NamePos = realName.pos
	}
	if p.atPunct("(") {
		arguments, err := p.parseArguments()
		if err != nil {
			return nil, err
		}
		field.Args = arguments
	}
	directives, err := p.parseDirectives()
	if err != nil {
		return nil, err
	}
	field.Directives = directives
	if p.atPunct("{") {
		set, err := p.parseSelectionSet()
		if err != nil {
			return nil, err
		}
		field.SelectionSet = set
	}
	return field, nil
}

func (p *graphqlParser) parseArguments() ([]*argument, error) {
	if err := p.consumePunct("("); err != nil {
		return nil, err
	}
	var arguments []*argument
	for !p.atPunct(")") && p.peek().kind != tokenEOF {
		name, err := p.consumeName()
		if err != nil {
			return nil, err
		}
		if err := p.consumePunct(":"); err != nil {
			return nil, err
		}
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		arguments = append(arguments, &argument{Name: name.text, Pos: name.pos, Value: value})
		if p.atPunct(",") {
			p.next()
		}
	}
	if err := p.consumePunct(")"); err != nil {
		return nil, err
	}
	return arguments, nil
}

func (p *graphqlParser) parseDirectives() ([]*directive, error) {
	var directives []*directive
	seen := make(map[string]sourcePos)
	for p.atPunct("@") {
		at := p.next()
		name, err := p.consumeName()
		if err != nil {
			return nil, err
		}
		directive := &directive{Name: name.text, Pos: name.pos}
		if p.atPunct("(") {
			arguments, err := p.parseArguments()
			if err != nil {
				return nil, err
			}
			directive.Args = arguments
		}
		if first, exists := seen[directive.Name]; exists {
			return nil, &locatedError{
				Code:    ErrDuplicateDirective,
				Pos:     directive.Pos,
				Message: fmt.Sprintf("directive @%s repeated on the same location (first at %d:%d)", directive.Name, first.Line, first.Column),
			}
		}
		seen[directive.Name] = directive.Pos
		directives = append(directives, directive)
		_ = at
	}
	return directives, nil
}

func (p *graphqlParser) parseValue() (*valueNode, error) {
	current := p.peek()
	switch {
	case current.kind == tokenPunct && current.text == "$":
		p.next()
		name, err := p.consumeName()
		if err != nil {
			return nil, err
		}
		return &valueNode{Kind: valueVariable, Pos: name.pos, Name: name.text}, nil
	case current.kind == tokenPunct && current.text == "[":
		p.next()
		var items []*valueNode
		for !p.atPunct("]") && p.peek().kind != tokenEOF {
			value, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			items = append(items, value)
			if p.atPunct(",") {
				p.next()
			}
		}
		if err := p.consumePunct("]"); err != nil {
			return nil, err
		}
		return &valueNode{Kind: valueList, Pos: current.pos, Items: items}, nil
	case current.kind == tokenPunct && current.text == "{":
		p.next()
		var fields []objectField
		for !p.atPunct("}") && p.peek().kind != tokenEOF {
			name, err := p.consumeName()
			if err != nil {
				return nil, err
			}
			if err := p.consumePunct(":"); err != nil {
				return nil, err
			}
			value, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			fields = append(fields, objectField{Name: name.text, Pos: name.pos, Value: value})
			if p.atPunct(",") {
				p.next()
			}
		}
		if err := p.consumePunct("}"); err != nil {
			return nil, err
		}
		return &valueNode{Kind: valueObject, Pos: current.pos, Fields: fields}, nil
	case current.kind == tokenString:
		p.next()
		text, err := decodeGraphQLString(current.text)
		if err != nil {
			return nil, p.errorf(current.pos, "%v", err)
		}
		return &valueNode{Kind: valueString, Pos: current.pos, Raw: current.text, Str: text}, nil
	case current.kind == tokenNumber:
		p.next()
		if integer, err := strconv.ParseInt(current.text, 10, 64); err == nil {
			return &valueNode{Kind: valueInt, Pos: current.pos, Raw: current.text, Int: integer}, nil
		}
		floatValue, err := strconv.ParseFloat(current.text, 64)
		if err != nil {
			return nil, p.errorf(current.pos, "invalid number %q", current.text)
		}
		return &valueNode{Kind: valueFloat, Pos: current.pos, Raw: current.text, Float: floatValue}, nil
	case current.kind == tokenName:
		p.next()
		switch current.text {
		case "true":
			return &valueNode{Kind: valueBool, Pos: current.pos, Bool: true, Raw: current.text}, nil
		case "false":
			return &valueNode{Kind: valueBool, Pos: current.pos, Bool: false, Raw: current.text}, nil
		case "null":
			return &valueNode{Kind: valueNull, Pos: current.pos, Raw: current.text}, nil
		default:
			return &valueNode{Kind: valueEnum, Pos: current.pos, Name: current.text, Raw: current.text}, nil
		}
	default:
		return nil, p.errorf(current.pos, "expected a value but found %q", current.text)
	}
}

func decodeGraphQLString(raw string) (string, error) {
	if strings.HasPrefix(raw, `"""`) {
		if len(raw) < 6 {
			return "", fmt.Errorf("invalid block string")
		}
		return raw[3 : len(raw)-3], nil
	}
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", fmt.Errorf("invalid string literal")
	}
	var builder strings.Builder
	for index := 1; index < len(raw)-1; index++ {
		if raw[index] != '\\' {
			builder.WriteByte(raw[index])
			continue
		}
		index++
		if index >= len(raw)-1 {
			break
		}
		switch raw[index] {
		case 'n':
			builder.WriteByte('\n')
		case 'r':
			builder.WriteByte('\r')
		case 't':
			builder.WriteByte('\t')
		case 'b':
			builder.WriteByte('\b')
		case 'f':
			builder.WriteByte('\f')
		case '"':
			builder.WriteByte('"')
		case '\\':
			builder.WriteByte('\\')
		case '/':
			builder.WriteByte('/')
		case 'u':
			if index+4 >= len(raw) {
				return "", fmt.Errorf("invalid unicode escape")
			}
			value, err := strconv.ParseUint(raw[index+1:index+5], 16, 32)
			if err != nil {
				return "", err
			}
			builder.WriteRune(rune(value))
			index += 4
		default:
			builder.WriteByte(raw[index])
		}
	}
	return builder.String(), nil
}

func valueToAny(value *valueNode) any {
	if value == nil {
		return nil
	}
	switch value.Kind {
	case valueInt:
		return value.Int
	case valueFloat:
		return value.Float
	case valueString:
		return value.Str
	case valueBool:
		return value.Bool
	case valueNull:
		return nil
	case valueEnum:
		return value.Name
	case valueList:
		items := make([]any, 0, len(value.Items))
		for _, item := range value.Items {
			items = append(items, valueToAny(item))
		}
		return items
	case valueObject:
		result := make(map[string]any, len(value.Fields))
		for _, field := range value.Fields {
			result[field.Name] = valueToAny(field.Value)
		}
		return result
	default:
		return nil
	}
}

func renderGraphQLDocument(document *documentAST) string {
	var builder strings.Builder
	for _, operation := range document.Operations {
		renderOperation(&builder, operation)
	}
	for _, fragment := range document.Fragments {
		renderFragment(&builder, fragment)
	}
	return builder.String()
}

func renderOperation(builder *strings.Builder, operation *operationNode) {
	if operation.Name != "" || operation.Kind != "query" {
		builder.WriteString(operation.Kind)
		if operation.Name != "" {
			builder.WriteByte(' ')
			builder.WriteString(operation.Name)
		}
	}
	if len(operation.Variables) > 0 {
		builder.WriteByte('(')
		for index, variable := range operation.Variables {
			if index > 0 {
				builder.WriteByte(',')
			}
			builder.WriteByte('$')
			builder.WriteString(variable.Name)
			if variable.Type != "" {
				builder.WriteByte(':')
				builder.WriteString(variable.Type)
			}
			if variable.Default != nil {
				builder.WriteString("=")
				renderValue(builder, variable.Default)
			}
		}
		builder.WriteByte(')')
	}
	renderDirectives(builder, operation.Directives)
	renderSelectionSet(builder, operation.Selections)
}

func renderFragment(builder *strings.Builder, fragment *fragmentNode) {
	builder.WriteString("fragment ")
	builder.WriteString(fragment.Name)
	builder.WriteString(" on ")
	builder.WriteString(fragment.TypeName)
	renderDirectives(builder, fragment.Directives)
	renderSelectionSet(builder, fragment.SelectionSet)
}

func renderSelectionSet(builder *strings.Builder, selections []selection) {
	builder.WriteByte('{')
	for _, selection := range selections {
		switch node := selection.(type) {
		case *fieldNode:
			if node.Alias != "" {
				builder.WriteString(node.Alias)
				builder.WriteByte(':')
			}
			builder.WriteString(node.Name)
			renderArguments(builder, node.Args)
			renderDirectives(builder, node.Directives)
			if len(node.SelectionSet) > 0 {
				renderSelectionSet(builder, node.SelectionSet)
			}
		case *spreadNode:
			builder.WriteString("...")
			builder.WriteString(node.Name)
			renderDirectives(builder, node.Directives)
		case *inlineFragment:
			builder.WriteString("...")
			if node.TypeName != "" {
				builder.WriteString(" on ")
				builder.WriteString(node.TypeName)
			}
			renderDirectives(builder, node.Directives)
			renderSelectionSet(builder, node.SelectionSet)
		}
	}
	builder.WriteByte('}')
}

func renderArguments(builder *strings.Builder, arguments []*argument) {
	if len(arguments) == 0 {
		return
	}
	builder.WriteByte('(')
	for index, argument := range arguments {
		if index > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(argument.Name)
		builder.WriteByte(':')
		renderValue(builder, argument.Value)
	}
	builder.WriteByte(')')
}

func renderDirectives(builder *strings.Builder, directives []*directive) {
	for _, directive := range directives {
		builder.WriteByte('@')
		builder.WriteString(directive.Name)
		renderArguments(builder, directive.Args)
	}
}

func renderValue(builder *strings.Builder, value *valueNode) {
	if value == nil {
		builder.WriteString("null")
		return
	}
	switch value.Kind {
	case valueVariable:
		builder.WriteByte('$')
		builder.WriteString(value.Name)
	case valueInt:
		builder.WriteString(strconv.FormatInt(value.Int, 10))
	case valueFloat:
		builder.WriteString(value.Raw)
	case valueString:
		builder.WriteString(strconv.Quote(value.Str))
	case valueBool:
		if value.Bool {
			builder.WriteString("true")
		} else {
			builder.WriteString("false")
		}
	case valueNull:
		builder.WriteString("null")
	case valueEnum:
		builder.WriteString(value.Name)
	case valueList:
		builder.WriteByte('[')
		for index, item := range value.Items {
			if index > 0 {
				builder.WriteByte(',')
			}
			renderValue(builder, item)
		}
		builder.WriteByte(']')
	case valueObject:
		builder.WriteByte('{')
		for index, field := range value.Fields {
			if index > 0 {
				builder.WriteByte(',')
			}
			builder.WriteString(field.Name)
			builder.WriteByte(':')
			renderValue(builder, field.Value)
		}
		builder.WriteByte('}')
	}
}

func fingerprintGraphQLDocument(document *documentAST, variables map[string]any) (string, error) {
	canonical := renderGraphQLDocument(document)
	var operation *operationNode
	if len(document.Operations) > 0 {
		operation = document.Operations[0]
	}
	variableKey, err := canonicalVariables(operation, variables)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte(canonical))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(variableKey))
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func canonicalVariables(operation *operationNode, variables map[string]any) (string, error) {
	merged := make(map[string]any)
	if operation != nil {
		for _, definition := range operation.Variables {
			if value, exists := variables[definition.Name]; exists {
				merged[definition.Name] = value
			} else if definition.Default != nil {
				merged[definition.Name] = valueToAny(definition.Default)
			}
		}
	}
	for name, value := range variables {
		merged[name] = value
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func canonicalQueryText(query string) (string, error) {
	document, err := parseGraphQLDocument(query)
	if err != nil {
		return "", err
	}
	return renderGraphQLDocument(document), nil
}
