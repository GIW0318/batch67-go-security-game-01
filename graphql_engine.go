package task

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func validateGateConfig(config GateConfig) error {
	if config.MaxDepth <= 0 ||
		config.MaxComplexity <= 0 ||
		config.MaxAliases <= 0 ||
		config.MaxFragments <= 0 ||
		config.MaxFragmentUses <= 0 ||
		config.MaxFragmentDepth <= 0 ||
		config.MaxFragmentExpansions <= 0 ||
		config.MaxAliasFanout <= 0 ||
		config.MaxBatchOperations <= 0 ||
		config.MaxPageSize <= 0 ||
		config.MaxQueryBytes <= 0 ||
		config.WindowTicks <= 0 ||
		config.WindowBudget <= 0 ||
		config.GlobalWindowBudget <= 0 ||
		config.DefaultWeight <= 0 {
		return fmt.Errorf("%w: every configuration limit must be positive", ErrInvalidConfig)
	}
	return nil
}

func validateFieldSpec(spec FieldSpec) error {
	if spec.Weight <= 0 {
		return fmt.Errorf("%w: weight must be positive", ErrInvalidFieldSpec)
	}
	if spec.Path == "" || strings.HasPrefix(spec.Path, ".") || strings.HasSuffix(spec.Path, ".") {
		return fmt.Errorf("%w: path must be a non-empty dotted path", ErrInvalidFieldSpec)
	}
	for _, segment := range strings.Split(spec.Path, ".") {
		if segment == "" || !isGraphQLName(segment) {
			return fmt.Errorf("%w: invalid path segment %q", ErrInvalidFieldSpec, segment)
		}
	}
	return nil
}

func isGraphQLName(name string) bool {
	if name == "" || !isNameStart(name[0]) {
		return false
	}
	for index := 1; index < len(name); index++ {
		if !isNamePart(name[index]) {
			return false
		}
	}
	return true
}

func floorWindowStart(now int64, ticks int64) int64 {
	if ticks <= 0 {
		return now
	}
	remainder := now % ticks
	if remainder < 0 {
		remainder += ticks
	}
	return now - remainder
}

func saturatingMultiply(left int, right int) int {
	if left <= 0 || right <= 0 {
		return 0
	}
	if left > math.MaxInt/right {
		return math.MaxInt
	}
	return left * right
}

func saturatingAdd(left int, right int) int {
	if right <= 0 {
		return left
	}
	if left > math.MaxInt-right {
		return math.MaxInt
	}
	return left + right
}

type compiledQuery struct {
	document Document
	items    []CostItem
	deepest  CostItem
	hasDeep  bool
}

func (g *GraphqlCostGate) compileLocked(query string, variables map[string]any) (Document, []CostItem, error) {
	if len(query) > g.cfg.MaxQueryBytes {
		return Document{}, nil, &locatedError{
			Code:    ErrQueryTooLarge,
			Pos:     sourcePos{},
			Message: fmt.Sprintf("query is %d bytes; limit is %d", len(query), g.cfg.MaxQueryBytes),
		}
	}
	ast, err := parseGraphQLDocument(query)
	if err != nil {
		return Document{}, nil, err
	}
	if len(ast.Operations) != 1 {
		return Document{}, nil, &locatedError{
			Code:    ErrInvalidQuery,
			Pos:     ast.PeekEndPosition(),
			Message: fmt.Sprintf("expected exactly one operation, found %d", len(ast.Operations)),
		}
	}
	fingerprint, err := fingerprintGraphQLDocument(ast, variables)
	if err != nil {
		return Document{}, nil, err
	}
	expander := newFragmentExpander(g.cfg, g.fields, ast, variables)
	if expandErr := expander.expand(); expandErr != nil {
		doc := expander.document(fingerprint)
		return doc, expander.items, expandErr
	}
	doc := expander.document(fingerprint)
	compiled := compiledQuery{document: doc, items: expander.items, deepest: expander.deepest, hasDeep: expander.hasDeep}
	_ = compiled
	return doc, expander.items, nil
}

func (d *documentAST) PeekEndPosition() sourcePos {
	if len(d.Operations) > 0 {
		return d.Operations[len(d.Operations)-1].Pos
	}
	if len(d.Fragments) > 0 {
		return d.Fragments[len(d.Fragments)-1].NamePos
	}
	return sourcePos{Line: 1, Column: 1}
}

type expansionContext struct {
	fieldDepth    int
	fragmentDepth int
	path          []string
	multiplier    int
}

type fragmentExpander struct {
	config    GateConfig
	fields    map[string]FieldSpec
	ast       *documentAST
	variables map[string]any
	resolved  map[string]any
	fragments map[string]*fragmentNode

	items      []CostItem
	depth      int
	deepest    CostItem
	hasDeep    bool
	fieldCount int
	aliasCount int
	complexity int
	expansions int
}

func newFragmentExpander(config GateConfig, fields map[string]FieldSpec, ast *documentAST, variables map[string]any) *fragmentExpander {
	fragmentMap := make(map[string]*fragmentNode, len(ast.Fragments))
	for _, fragment := range ast.Fragments {
		fragmentMap[fragment.Name] = fragment
	}
	return &fragmentExpander{
		config:    config,
		fields:    fields,
		ast:       ast,
		variables: variables,
		resolved:  make(map[string]any),
		fragments: fragmentMap,
	}
}

func (e *fragmentExpander) document(fingerprint string) Document {
	operation := e.ast.Operations[0]
	operationMetrics := Operation{
		Name:       operation.Name,
		Kind:       operation.Kind,
		Depth:      e.depth,
		Complexity: e.complexity,
		Fields:     e.fieldCount,
		Aliases:    e.aliasCount,
		Fragments:  len(e.ast.Fragments),
	}
	return Document{
		Operations:  []Operation{operationMetrics},
		Depth:       e.depth,
		Complexity:  e.complexity,
		Fields:      e.fieldCount,
		Aliases:     e.aliasCount,
		Fragments:   len(e.ast.Fragments),
		Fingerprint: fingerprint,
	}
}

func (e *fragmentExpander) expand() error {
	if err := e.resolveVariables(); err != nil {
		return err
	}
	if len(e.ast.Fragments) > e.config.MaxFragments {
		first := e.ast.Fragments[e.config.MaxFragments]
		return e.located(ErrFragmentAmplified, first.NamePos, "", "fragment definition count %d exceeds limit %d", len(e.ast.Fragments), e.config.MaxFragments)
	}
	if err := e.checkSyntacticUses(); err != nil {
		return err
	}
	if err := e.checkCycles(); err != nil {
		return err
	}
	return e.walkSelections(e.ast.Operations[0].Selections, expansionContext{multiplier: 1})
}

func (e *fragmentExpander) resolveVariables() error {
	declared := make(map[string]bool)
	for _, definition := range e.ast.Operations[0].Variables {
		declared[definition.Name] = true
		if value, exists := e.variables[definition.Name]; exists {
			e.resolved[definition.Name] = value
			continue
		}
		if definition.Default != nil {
			e.resolved[definition.Name] = valueToAny(definition.Default)
			continue
		}
		return e.located(ErrMissingVariable, definition.Pos, "", "variable $%s has no value and no default", definition.Name)
	}
	for name, value := range e.variables {
		e.resolved[name] = value
	}
	_ = declared
	return nil
}

func (e *fragmentExpander) checkSyntacticUses() error {
	uses := make(map[string]int)
	for _, spread := range e.ast.Spreads {
		fragment, exists := e.fragments[spread.Name]
		if !exists {
			return e.located(ErrInvalidQuery, spread.NamePos, "", "unknown fragment %q", spread.Name)
		}
		_ = fragment
		uses[spread.Name]++
		if uses[spread.Name] > e.config.MaxFragmentUses {
			return e.located(ErrFragmentAmplified, spread.NamePos, "", "fragment %q has %d syntactic spreads; limit is %d", spread.Name, uses[spread.Name], e.config.MaxFragmentUses)
		}
	}
	return nil
}

func collectSpreadNodes(selections []selection) []*spreadNode {
	var spreads []*spreadNode
	for _, selection := range selections {
		switch node := selection.(type) {
		case *spreadNode:
			spreads = append(spreads, node)
		case *inlineFragment:
			spreads = append(spreads, collectSpreadNodes(node.SelectionSet)...)
		case *fieldNode:
			spreads = append(spreads, collectSpreadNodes(node.SelectionSet)...)
		}
	}
	return spreads
}

func (e *fragmentExpander) checkCycles() error {
	state := make(map[string]int)
	var cycleSpread *spreadNode
	var visit func(string) bool
	visit = func(name string) bool {
		state[name] = 1
		for _, spread := range collectSpreadNodes(e.fragments[name].SelectionSet) {
			target := spread.Name
			if _, exists := e.fragments[target]; !exists {
				continue
			}
			if state[target] == 1 {
				cycleSpread = spread
				return true
			}
			if state[target] == 0 && visit(target) {
				return true
			}
		}
		state[name] = 2
		return false
	}
	for _, fragment := range e.ast.Fragments {
		if state[fragment.Name] == 0 && visit(fragment.Name) {
			break
		}
	}
	if cycleSpread != nil {
		return e.located(ErrFragmentCycle, cycleSpread.NamePos, "", "fragment cycle detected at ...%s", cycleSpread.Name)
	}
	return nil
}

func (e *fragmentExpander) walkSelections(selections []selection, context expansionContext) error {
	for _, selection := range selections {
		switch node := selection.(type) {
		case *fieldNode:
			if err := e.walkField(node, context); err != nil {
				return err
			}
		case *spreadNode:
			if err := e.walkSpread(node, context); err != nil {
				return err
			}
		case *inlineFragment:
			if err := e.walkSelections(node.SelectionSet, context); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *fragmentExpander) walkSpread(spread *spreadNode, context expansionContext) error {
	e.expansions++
	path := strings.Join(context.path, ".")
	if e.expansions > e.config.MaxFragmentExpansions {
		return e.located(ErrFragmentAmplified, spread.NamePos, path, "total fragment expansions %d exceeds limit %d", e.expansions, e.config.MaxFragmentExpansions)
	}
	fragment := e.fragments[spread.Name]
	newDepth := context.fragmentDepth + 1
	if newDepth > e.config.MaxFragmentDepth {
		return e.located(ErrFragmentDepth, spread.NamePos, path, "fragment nesting depth %d exceeds limit %d", newDepth, e.config.MaxFragmentDepth)
	}
	childContext := context
	childContext.fragmentDepth = newDepth
	return e.walkSelections(fragment.SelectionSet, childContext)
}

func (e *fragmentExpander) walkField(field *fieldNode, context expansionContext) error {
	fieldDepth := context.fieldDepth + 1
	pathSegments := make([]string, 0, len(context.path)+1)
	pathSegments = append(pathSegments, context.path...)
	pathSegments = append(pathSegments, field.Name)
	path := strings.Join(pathSegments, ".")

	pageSize, hasPagination, err := e.paginationPage(field, path)
	if err != nil {
		return err
	}
	spec, registered := e.fields[path]
	if !registered {
		spec = FieldSpec{Path: path, Weight: e.config.DefaultWeight}
	}
	itemPageSize := 1
	ownMultiplier := 1
	if spec.List && hasPagination {
		itemPageSize = pageSize
		ownMultiplier = pageSize
	}
	multiplier := saturatingMultiply(context.multiplier, ownMultiplier)
	cost := saturatingMultiply(spec.Weight, multiplier)
	item := CostItem{
		Path:       path,
		Alias:      field.Alias,
		Weight:     spec.Weight,
		PageSize:   itemPageSize,
		Multiplier: multiplier,
		Cost:       cost,
		Line:       field.NamePos.Line,
		Column:     field.NamePos.Column,
	}
	e.items = append(e.items, item)
	e.fieldCount++
	if field.Alias != "" {
		e.aliasCount++
	}
	if fieldDepth > e.depth {
		e.depth = fieldDepth
		e.deepest = item
		e.hasDeep = true
	}
	e.complexity = saturatingAdd(e.complexity, cost)

	childContext := context
	childContext.fieldDepth = fieldDepth
	childContext.path = pathSegments
	childContext.multiplier = multiplier
	if len(field.SelectionSet) > 0 {
		return e.walkSelections(field.SelectionSet, childContext)
	}
	return nil
}

func (e *fragmentExpander) paginationPage(field *fieldNode, path string) (int, bool, error) {
	var firstArgument *argument
	var lastArgument *argument
	for _, arg := range field.Args {
		switch arg.Name {
		case "first":
			firstArgument = arg
		case "last":
			lastArgument = arg
		}
	}
	if firstArgument != nil && lastArgument != nil {
		return 0, true, e.located(ErrPaginationLimit, field.NamePos, path, "first and last pagination arguments cannot be used together")
	}
	paginationArgument := firstArgument
	if paginationArgument == nil {
		paginationArgument = lastArgument
	}
	if paginationArgument == nil {
		return 1, false, nil
	}
	page, err := e.resolvePaginationValue(paginationArgument.Value, field, path)
	if err != nil {
		return 0, true, err
	}
	if page <= 0 || page > e.config.MaxPageSize {
		return 0, true, e.located(ErrPaginationLimit, field.NamePos, path, "pagination value %d is outside 1..%d", page, e.config.MaxPageSize)
	}
	return page, true, nil
}

func (e *fragmentExpander) resolvePaginationValue(value *valueNode, field *fieldNode, path string) (int, error) {
	if value == nil {
		return 0, e.located(ErrPaginationLimit, field.NamePos, path, "pagination value is missing")
	}
	if value.Kind == valueVariable {
		raw, exists := e.resolved[value.Name]
		if !exists {
			return 0, e.located(ErrMissingVariable, value.Pos, path, "variable $%s has no value and no default", value.Name)
		}
		return pageFromAny(raw, field, path, e)
	}
	if value.Kind == valueInt {
		if value.Int < 0 || value.Int > math.MaxInt {
			return 0, e.located(ErrPaginationLimit, field.NamePos, path, "pagination value %d is invalid", value.Int)
		}
		return int(value.Int), nil
	}
	return 0, e.located(ErrPaginationLimit, field.NamePos, path, "pagination argument must be a positive integer")
}

func pageFromAny(raw any, field *fieldNode, path string, expander *fragmentExpander) (int, error) {
	switch number := raw.(type) {
	case int:
		return number, nil
	case int8:
		return int(number), nil
	case int16:
		return int(number), nil
	case int32:
		return int(number), nil
	case int64:
		return int(number), nil
	case uint:
		return int(number), nil
	case uint8:
		return int(number), nil
	case uint16:
		return int(number), nil
	case uint32:
		return int(number), nil
	case uint64:
		return int(number), nil
	case float64:
		if math.Trunc(number) != number || number < 0 || number > float64(math.MaxInt) {
			return 0, expander.located(ErrPaginationLimit, field.NamePos, path, "pagination variable must be a positive integer")
		}
		return int(number), nil
	case float32:
		return pageFromAny(float64(number), field, path, expander)
	case json.Number:
		parsed, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil {
			return 0, expander.located(ErrPaginationLimit, field.NamePos, path, "pagination variable %q is not an integer", number.String())
		}
		return int(parsed), nil
	default:
		return 0, expander.located(ErrPaginationLimit, field.NamePos, path, "pagination variable has unsupported type %T", raw)
	}
}

func (e *fragmentExpander) located(code error, pos sourcePos, path string, format string, args ...any) error {
	return &locatedError{Code: code, Pos: pos, Path: path, Message: fmt.Sprintf(format, args...)}
}

func decisionFromDocument(document Document, remaining int) Decision {
	return Decision{
		Allowed:     false,
		Depth:       document.Depth,
		Complexity:  document.Complexity,
		Cost:        document.Complexity,
		Aliases:     document.Aliases,
		Fragments:   document.Fragments,
		Remaining:   remaining,
		Fingerprint: document.Fingerprint,
	}
}

func policyRejection(document Document, items []CostItem, config GateConfig, remaining int) (Decision, bool, string) {
	if document.Depth > config.MaxDepth {
		decision := decisionFromDocument(document, remaining)
		decision.Stage = "depth"
		decision.Reason = fmt.Sprintf("query depth %d exceeds limit %d", document.Depth, config.MaxDepth)
		if item, ok := deepestItem(items); ok {
			decision.Path = item.Path
			decision.Line = item.Line
			decision.Column = item.Column
		}
		return decision, true, "depth"
	}

	aliasFanout := make(map[string]int)
	for _, item := range items {
		if item.Alias == "" {
			continue
		}
		aliasFanout[item.Path]++
		if aliasFanout[item.Path] > config.MaxAliasFanout {
			decision := decisionFromDocument(document, remaining)
			decision.Stage = "alias"
			decision.Path = item.Path
			decision.Line = item.Line
			decision.Column = item.Column
			decision.Reason = fmt.Sprintf("field %s has %d aliases; fanout limit is %d", item.Path, aliasFanout[item.Path], config.MaxAliasFanout)
			return decision, true, "alias"
		}
	}

	if document.Aliases > config.MaxAliases {
		count := 0
		for _, item := range items {
			if item.Alias == "" {
				continue
			}
			count++
			if count > config.MaxAliases {
				decision := decisionFromDocument(document, remaining)
				decision.Stage = "alias"
				decision.Path = item.Path
				decision.Line = item.Line
				decision.Column = item.Column
				decision.Reason = fmt.Sprintf("total alias count %d exceeds limit %d", document.Aliases, config.MaxAliases)
				return decision, true, "alias"
			}
		}
	}

	if document.Complexity > config.MaxComplexity {
		decision := decisionFromDocument(document, remaining)
		decision.Stage = "complexity"
		decision.Reason = fmt.Sprintf("query complexity %d exceeds budget %d", document.Complexity, config.MaxComplexity)
		cumulative := 0
		for _, item := range items {
			cumulative = saturatingAdd(cumulative, item.Cost)
			if cumulative > config.MaxComplexity {
				decision.Path = item.Path
				decision.Line = item.Line
				decision.Column = item.Column
				break
			}
		}
		return decision, true, "complexity"
	}

	return Decision{}, false, ""
}

func deepestItem(items []CostItem) (CostItem, bool) {
	if len(items) == 0 {
		return CostItem{}, false
	}
	best := items[0]
	bestDepth := strings.Count(best.Path, ".") + 1
	for _, item := range items[1:] {
		depth := strings.Count(item.Path, ".") + 1
		if depth >= bestDepth {
			best = item
			bestDepth = depth
		}
	}
	return best, true
}

func compileRejectionDecision(err error, document Document, remaining int) Decision {
	decision := decisionFromDocument(document, remaining)
	decision.Allowed = false
	var located *locatedError
	if errorsAsLocated(err, &located) {
		decision.Path = located.Path
		decision.Line = located.Pos.Line
		decision.Column = located.Pos.Column
		decision.Reason = located.Error()
	} else {
		decision.Reason = err.Error()
	}
	switch {
	case errorIs(err, ErrMissingVariable):
		decision.Stage = "variable"
	case errorIs(err, ErrFragmentCycle), errorIs(err, ErrFragmentDepth), errorIs(err, ErrFragmentAmplified):
		decision.Stage = "fragment"
	case errorIs(err, ErrPaginationLimit):
		decision.Stage = "pagination"
	default:
		decision.Stage = "parse"
	}
	return decision
}

func errorsAsLocated(err error, target **locatedError) bool {
	for err != nil {
		if located, ok := err.(*locatedError); ok {
			*target = located
			return true
		}
		type unwrapper interface{ Unwrap() error }
		unwrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = unwrapped.Unwrap()
	}
	return false
}

func errorIs(err error, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		unwrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = unwrapped.Unwrap()
	}
	return false
}
