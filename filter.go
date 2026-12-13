package rqp

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type StateOR byte

const (
	NoOR StateOR = iota
	StartOR
	InOR
	EndOR
)

// Filter represents a filter defined in the query part of URL
type Filter struct {
	Key       string // key from URL (eg. "id[eq]")
	Name      string // name of filter, takes from Key (eg. "id")
	Method    Method // compare method, takes from Key (eg. EQ)
	Value     any
	ValueType string // type of Value, can be "int", "bool", "date" or "string"
	OR        StateOR
}

// detectValidation
// name - only name without method
// validations - must be q.validations
func detectValidation(name string, validations Validations) (ValidationFunc, bool) {

	for k, v := range validations {
		if n, _, _ := strings.Cut(k, ":"); n == name {
			return v, true
		}
	}

	return nil, false
}

// detectType
func detectType(name string, validations Validations) string {

	for k := range validations {
		n, tags, ok := strings.Cut(k, ":")
		if !ok || n != name {
			continue
		}
		typ, _, _ := strings.Cut(tags, ":")
		switch typ {
		case "int", "i":
			return "int"
		case "bool", "b":
			return "bool"
		case "date":
			return "date"
		default:
			return "string"
		}
	}

	return "string"
}

func isNotNull(f *Filter) bool {
	s, ok := f.Value.(string)
	if !ok {
		return false
	}
	return f.Method == NOT && strings.ToUpper(s) == NULL
}

// rawKey - url key
// value - must be one value (if need IN method then values must be separated by comma (,))
func newFilter(rawKey string, value string, delimiter string, validations Validations) (*Filter, error) {
	f := &Filter{
		Key: rawKey,
	}

	// set Key, Name, Method
	if err := f.parseKey(rawKey); err != nil {
		return nil, err
	}

	// detect have we validator func definition on this parameter or not
	validate, ok := detectValidation(f.Name, validations)
	if !ok {
		return nil, ErrValidationNotFound
	}

	// detect type by key names in validations
	valueType := detectType(f.Name, validations)
	f.ValueType = valueType

	if err := f.parseValue(valueType, value, delimiter); err != nil {
		return nil, err
	}

	if !isNotNull(f) && validate != nil {
		if err := f.validate(validate); err != nil {
			return nil, err
		}
	}

	return f, nil
}

func (f *Filter) validate(validate ValidationFunc) error {

	switch value := f.Value.(type) {
	case []int:
		for _, v := range value {
			if err := validate(v); err != nil {
				return err
			}
		}
	case []string:
		for _, v := range value {
			if err := validate(v); err != nil {
				return err
			}
		}
	case int, bool, string:
		// Skip validation for NULL values as they are handled specially
		if IsNullOrEmpty(f.Value) {
			return nil
		}
		err := validate(f.Value)
		if err != nil {
			return err
		}
	}

	return nil
}

// parseKey parses key to set f.Name and f.Method
//
//	id[eq] -> f.Name = "id", f.Method = EQ
func (f *Filter) parseKey(key string) error {

	// default Method is EQ
	f.Method = EQ

	spos := strings.Index(key, "[")
	if spos != -1 {
		f.Name = key[:spos]
		epos := strings.Index(key[spos:], "]")
		if epos != -1 {
			// go inside brekets
			spos = spos + 1
			epos = spos + epos - 1

			if epos-spos > 0 {
				f.Method = Method(strings.ToUpper(key[spos:epos]))
				if _, ok := translateMethods[f.Method]; !ok {
					return ErrUnknownMethod
				}
			}
		}
	} else {
		f.Name = key
	}

	return nil
}

// parseValue parses value depends on its type
func (f *Filter) parseValue(valueType string, value string, delimiter string) error {

	var list []string

	if strings.Contains(value, delimiter) && (f.Method == IN || f.Method == NIN) {
		list = strings.Split(value, delimiter)
	} else {
		list = append(list, value)
	}

	switch valueType {
	case "int":
		err := f.setInt(list)
		if err != nil {
			return err
		}
	case "bool":
		err := f.setBool(list)
		if err != nil {
			return err
		}
	case "date":
		err := f.setDate(list)
		if err != nil {
			return err
		}
	default: // str, string and all other unknown types will handle as string
		err := f.setString(list)
		if err != nil {
			return err
		}
	}

	return nil
}

// Where returns condition expression
func (f *Filter) Where() (string, error) {
	var exp string

	if f.isDateRange() {
		return f.dateWhere()
	}

	switch f.Method {
	case EQ, NE, GT, LT, GTE, LTE, LIKE, ILIKE, NLIKE, NILIKE:
		exp = fmt.Sprintf("%s %s ?", f.Name, translateMethods[f.Method])
		return exp, nil
	case IS, NOT:
		if !IsNullOrEmpty(f.Value) {
			return exp, ErrUnknownMethod
		}

		// Handling for anything else than text types
		if f.ValueType != "string" && f.ValueType != "date" {
			if f.Value == EMPTY {
				// bools and int's can not be empty
				return exp, ErrUnknownMethod
			}
			return fmt.Sprintf("%s %s NULL", f.Name, translateMethods[f.Method]), nil
		}

		if f.Value == NULL {
			return fmt.Sprintf("%s %s NULL", f.Name, translateMethods[f.Method]), nil
		}

		if f.Value == EMPTY {
			return fmt.Sprintf("%s %s ''", f.Name, translateMethods[f.Method]), nil
		}

		if f.Value == NULLOREMPTY {
			connector := "OR"
			if f.Method == NOT {
				connector = "AND"
			}

			return fmt.Sprintf("(%s %s NULL %s %s %s '')", f.Name, translateMethods[f.Method], connector, f.Name, translateMethods[f.Method]), nil
		}

		return exp, ErrUnknownMethod

	case IN, NIN:
		exp = fmt.Sprintf("%s %s (?)", f.Name, translateMethods[f.Method])
		exp, _, _ = in(exp, f.Value)
		return exp, nil
	case raw:
		return f.Name, nil
	default:
		return exp, ErrUnknownMethod
	}
}

// Args returns arguments slice depending on filter condition
func (f *Filter) Args() ([]any, error) {

	args := make([]any, 0)

	if f.isDateRange() {
		return f.dateArgs()
	}

	switch f.Method {
	case EQ, NE, GT, LT, GTE, LTE:
		args = append(args, f.Value)
		return args, nil
	case IS, NOT:
		if IsNullOrEmpty(f.Value) {
			args = append(args, f.Value)
			return args, nil
		}
		return nil, ErrUnknownMethod
	case LIKE, ILIKE, NLIKE, NILIKE:
		value := f.Value.(string)
		if len(value) >= 2 && strings.HasPrefix(value, "*") {
			value = "%" + value[1:]
		}
		if len(value) >= 2 && strings.HasSuffix(value, "*") {
			value = value[:len(value)-1] + "%"
		}
		args = append(args, value)
		return args, nil
	case IN, NIN:
		_, params, _ := in("?", f.Value)
		args = append(args, params...)
		return args, nil
	case raw:
		if f.Value == nil {
			return args, nil
		}

		if rawArgs, ok := f.Value.([]any); ok {
			args = append(args, rawArgs...)
			return args, nil
		}

		args = append(args, f.Value)
		return args, nil
	default:
		return nil, ErrUnknownMethod
	}
}

func (f *Filter) setInt(list []string) error {
	if len(list) == 1 {
		switch f.Method {
		case EQ, NE, GT, LT, GTE, LTE, IN, NIN:
			i, err := strconv.Atoi(list[0])
			if err != nil {
				return ErrBadFormat
			}
			f.Value = i
		case IS, NOT:
			if IsNullOrEmpty(strings.ToUpper(list[0])) {
				// We do handle all variants as null
				f.Value = NULL
				return nil
			}
			return ErrBadFormat
		default:
			return ErrMethodNotAllowed
		}
	} else {
		if f.Method != IN && f.Method != NIN {
			return ErrMethodNotAllowed
		}
		intSlice := make([]int, len(list))
		for i, s := range list {
			v, err := strconv.Atoi(s)
			if err != nil {
				return ErrBadFormat
			}
			intSlice[i] = v
		}
		f.Value = intSlice
	}
	return nil
}

func (f *Filter) setBool(list []string) error {
	if len(list) == 1 {
		if f.Method == IS || f.Method == NOT {
			if IsNullOrEmpty(strings.ToUpper(list[0])) {
				// We do handle all variants as null
				f.Value = NULL
				return nil
			}
			return ErrBadFormat
		}
		if f.Method != EQ {
			return ErrMethodNotAllowed
		}

		i, err := strconv.ParseBool(list[0])
		if err != nil {
			return ErrBadFormat
		}
		f.Value = i
	} else {
		return ErrMethodNotAllowed
	}
	return nil
}

func (f *Filter) setDate(list []string) error {
	if len(list) == 1 {
		switch f.Method {
		case EQ, NE, GT, LT, GTE, LTE, IN, NIN:
			date, err := ParseDate(list[0])
			if err != nil {
				return err
			}
			f.Value = date.Format(DateLayout)
			return nil
		case IS, NOT:
			v := strings.ToUpper(list[0])
			if IsNullOrEmpty(v) {
				f.Value = v
				return nil
			}
			return ErrBadFormat
		default:
			return ErrMethodNotAllowed
		}
	}

	if f.Method != IN && f.Method != NIN {
		return ErrMethodNotAllowed
	}

	dates := make([]string, len(list))
	for i, v := range list {
		date, err := ParseDate(v)
		if err != nil {
			return err
		}
		dates[i] = date.Format(DateLayout)
	}
	f.Value = dates

	return nil
}

// isDateRange reports whether the filter compares a date column against whole days.
// GTE and LT already address the start of a day and are handled like any other type.
func (f *Filter) isDateRange() bool {
	if f.ValueType != "date" {
		return false
	}
	switch f.Method {
	case EQ, NE, GT, LTE, IN, NIN:
		return true
	}
	return false
}

// dateWhere covers a whole day [X, X+1) per value, so columns holding a time of day
// or a zone offset match as well:
//
//	LTE X -> col < X+1
//	GT X  -> col >= X+1
//	EQ X  -> (col >= X AND col < X+1)
//	NE X  -> (col < X OR col >= X+1)
//	IN    -> (EQ X1 OR EQ X2 ...)
//	NIN   -> (NE X1 AND NE X2 ...)
//
// The column is compared directly instead of using date(col), which would shift
// values with a zone offset to UTC and prevent the use of an index.
func (f *Filter) dateWhere() (string, error) {
	switch f.Method {
	case LTE:
		return fmt.Sprintf("%s < ?", f.Name), nil
	case GT:
		return fmt.Sprintf("%s >= ?", f.Name), nil
	}

	dates, err := f.dateValues()
	if err != nil {
		return "", err
	}

	inDay := fmt.Sprintf("(%s >= ? AND %s < ?)", f.Name, f.Name)
	notInDay := fmt.Sprintf("(%s < ? OR %s >= ?)", f.Name, f.Name)

	var cond, connector string
	switch f.Method {
	case EQ, IN:
		cond, connector = inDay, " OR "
	case NE, NIN:
		cond, connector = notInDay, " AND "
	}

	if len(dates) == 1 {
		return cond, nil
	}

	conds := make([]string, len(dates))
	for i := range dates {
		conds[i] = cond
	}
	return "(" + strings.Join(conds, connector) + ")", nil
}

// dateArgs returns the arguments matching the placeholders of dateWhere.
func (f *Filter) dateArgs() ([]any, error) {
	dates, err := f.dateValues()
	if err != nil {
		return nil, err
	}

	args := make([]any, 0, 2*len(dates))
	for _, d := range dates {
		next, err := nextDay(d)
		if err != nil {
			return nil, err
		}
		switch f.Method {
		case LTE, GT:
			args = append(args, next)
		default:
			args = append(args, d, next)
		}
	}
	return args, nil
}

func (f *Filter) dateValues() ([]string, error) {
	switch v := f.Value.(type) {
	case string:
		return []string{v}, nil
	case []string:
		if len(v) == 0 {
			return nil, ErrBadFormat
		}
		return v, nil
	}
	return nil, ErrBadFormat
}

// nextDay returns the day after the 2006-01-02 formatted date s.
func nextDay(s string) (string, error) {
	date, err := time.Parse(DateLayout, s)
	if err != nil {
		return "", ErrBadFormat
	}
	return date.AddDate(0, 0, 1).Format(DateLayout), nil
}

func (f *Filter) setString(list []string) error {
	if len(list) == 1 {
		switch f.Method {
		case EQ, NE, GT, LT, GTE, LTE, LIKE, ILIKE, NLIKE, NILIKE, IN, NIN:
			f.Value = list[0]
			return nil
		case IS, NOT:
			v := strings.ToUpper(list[0])
			if IsNullOrEmpty(v) {
				switch v {
				case NULL:
					f.Value = NULL
				case EMPTY:
					f.Value = EMPTY
				case NULLOREMPTY:
					f.Value = NULLOREMPTY
				default:
					f.Value = NULL
				}
				return nil
			}
			return ErrBadFormat
		default:
			return ErrMethodNotAllowed
		}
	} else {
		switch f.Method {
		case IN, NIN:
			f.Value = list
			return nil
		}
	}
	return ErrMethodNotAllowed
}
