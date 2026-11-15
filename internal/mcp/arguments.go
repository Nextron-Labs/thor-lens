package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// maxWindowMinutes bounds the correlation windows of get_events_around_time
// and find_related_events to ten years in each direction. Without a bound a
// large window overflowed time.Duration and inverted the queried range.
const maxWindowMinutes = 10 * 365 * 24 * 60

// maxExactInteger is the largest integer that a JSON number (a float64) holds
// exactly.
const maxExactInteger = 1<<53 - 1

// jsonNumberPattern is the JSON number grammar. strconv.ParseFloat alone also
// accepts "NaN", "Inf", hexadecimal and underscore forms.
var jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// integerArgument declares a whole-number argument. JSON Schema "integer"
// admits only whole numbers, so the argument gate rejects 2.5 instead of
// truncating it.
func integerArgument() mcpgo.PropertyOption {
	return func(schema map[string]any) { schema["type"] = "integer" }
}

// toolArguments is the argument contract of one tool: its input schema,
// compiled once at registration, so the schema a client reads from tools/list
// is the rule set the server enforces.
type toolArguments struct {
	properties map[string]argumentSchema
	allowed    []string
}

type argumentSchema struct {
	kind    string // JSON Schema type
	enum    []string
	minimum *float64
	maximum *float64
	items   *argumentSchema
}

func compileToolArguments(schema mcpgo.ToolInputSchema) toolArguments {
	contract := toolArguments{properties: make(map[string]argumentSchema, len(schema.Properties)), allowed: []string{}}
	for name, definition := range schema.Properties {
		contract.properties[name] = compileArgumentSchema(definition)
		contract.allowed = append(contract.allowed, name)
	}
	sort.Strings(contract.allowed)
	return contract
}

func compileArgumentSchema(raw any) argumentSchema {
	definition, _ := raw.(map[string]any)
	schema := argumentSchema{}
	schema.kind, _ = definition["type"].(string)
	schema.enum, _ = definition["enum"].([]string)
	// mcp.Min and mcp.Max store the bound with the type they were given.
	if value, ok := numericValue(definition["minimum"]); ok {
		schema.minimum = &value
	}
	if value, ok := numericValue(definition["maximum"]); ok {
		schema.maximum = &value
	}
	if items, ok := definition["items"].(map[string]any); ok {
		itemSchema := compileArgumentSchema(items)
		schema.items = &itemSchema
	}
	return schema
}

// decode checks a call's arguments against the contract before the handler
// runs and returns them in a form that the handler's mcp.Parse* calls read
// without coercion:
//
//   - null, "" and a blank string mean "not given": the key is dropped and the
//     handler applies its default;
//   - a value of the wrong type, outside the declared range or not among the
//     declared values is a tool error that names the argument;
//   - an argument the tool does not declare is a tool error that lists the
//     declared ones;
//   - numbers become float64 and enumerated strings their declared spelling.
//
// Lossless conversions stay accepted: a numeric string for a number, "true"
// or "false" for a boolean, and a number for a string (results report
// data_version as a number). A "_meta" key is request metadata, not an
// argument, and is dropped.
func (contract toolArguments) decode(raw any) (map[string]any, *mcpgo.CallToolResult) {
	if raw == nil {
		return map[string]any{}, nil
	}
	arguments, ok := raw.(map[string]any)
	if !ok {
		return nil, toolError("arguments must be a JSON object", map[string]any{"allowed_arguments": contract.allowed})
	}
	names := make([]string, 0, len(arguments))
	unknown := []string{}
	for name := range arguments {
		if _, declared := contract.properties[name]; declared {
			names = append(names, name)
		} else if name != "_meta" {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		message := "unknown argument "
		if len(unknown) > 1 {
			message = "unknown arguments "
		}
		return nil, toolError(message+strings.Join(unknown, ", "), map[string]any{
			"unknown_arguments": unknown, "allowed_arguments": contract.allowed,
		})
	}
	sort.Strings(names)
	decoded := make(map[string]any, len(names))
	for _, name := range names {
		value := arguments[name]
		if text, isText := value.(string); value == nil || isText && strings.TrimSpace(text) == "" {
			continue
		}
		schema := contract.properties[name]
		if number, isNumber := numericValue(value); isNumber && schema.kind == "string" {
			value = strconv.FormatFloat(number, 'f', -1, 64)
		}
		value, invalid := schema.decodeValue(name, value)
		if invalid != nil {
			return nil, invalid
		}
		decoded[name] = value
	}
	return decoded, nil
}

func (schema argumentSchema) decodeValue(name string, value any) (any, *mcpgo.CallToolResult) {
	switch schema.kind {
	case "string":
		text, ok := value.(string)
		if !ok {
			return nil, argumentTypeError(name, "a string")
		}
		if len(schema.enum) == 0 {
			return text, nil
		}
		for _, allowed := range schema.enum {
			if strings.EqualFold(strings.TrimSpace(text), allowed) {
				return allowed, nil
			}
		}
		return nil, toolError(fmt.Sprintf("%s must be one of: %s", name, strings.Join(schema.enum, ", ")), map[string]any{
			"argument": name, "allowed_values": schema.enum,
		})
	case "number", "integer":
		number, ok := numericValue(value)
		if text, isText := value.(string); isText {
			number, ok = parseJSONNumber(strings.TrimSpace(text))
		}
		if !ok {
			return nil, argumentTypeError(name, "a number")
		}
		if schema.kind == "integer" && (number != math.Trunc(number) || math.Abs(number) > maxExactInteger) {
			return nil, argumentTypeError(name, "an integer")
		}
		if schema.minimum != nil && number < *schema.minimum || schema.maximum != nil && number > *schema.maximum {
			return nil, schema.rangeError(name)
		}
		return number, nil
	case "boolean":
		if flag, ok := value.(bool); ok {
			return flag, nil
		}
		if text, ok := value.(string); ok {
			switch strings.ToLower(strings.TrimSpace(text)) {
			case "true":
				return true, nil
			case "false":
				return false, nil
			}
		}
		return nil, argumentTypeError(name, "true or false")
	case "array":
		items, ok := value.([]any)
		if texts, isTexts := value.([]string); isTexts {
			items, ok = make([]any, len(texts)), true
			for index, text := range texts {
				items[index] = text
			}
		}
		if !ok {
			return nil, argumentTypeError(name, "an array")
		}
		if schema.items == nil {
			return items, nil
		}
		decoded := make([]any, len(items))
		for index, item := range items {
			value, invalid := schema.items.decodeValue(fmt.Sprintf("%s[%d]", name, index), item)
			if invalid != nil {
				return nil, invalid
			}
			decoded[index] = value
		}
		return decoded, nil
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return nil, argumentTypeError(name, "a JSON object")
		}
	}
	return value, nil
}

func (schema argumentSchema) rangeError(name string) *mcpgo.CallToolResult {
	details := map[string]any{"argument": name}
	var message string
	switch {
	case schema.minimum != nil && schema.maximum != nil:
		message = fmt.Sprintf("%s must be between %s and %s", name, formatBound(*schema.minimum), formatBound(*schema.maximum))
	case schema.minimum != nil:
		message = fmt.Sprintf("%s must be %s or greater", name, formatBound(*schema.minimum))
	default:
		message = fmt.Sprintf("%s must be %s or less", name, formatBound(*schema.maximum))
	}
	if schema.minimum != nil {
		details["minimum"] = *schema.minimum
	}
	if schema.maximum != nil {
		details["maximum"] = *schema.maximum
	}
	return toolError(message, details)
}

func argumentTypeError(name, expected string) *mcpgo.CallToolResult {
	return toolError(fmt.Sprintf("%s must be %s", name, expected), map[string]any{"argument": name})
}

func formatBound(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// numericValue reads a number as JSON decoding produces it (float64) or as an
// in-process caller passes it.
func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	}
	return 0, false
}

func parseJSONNumber(text string) (float64, bool) {
	if !jsonNumberPattern.MatchString(text) {
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	return value, err == nil
}
