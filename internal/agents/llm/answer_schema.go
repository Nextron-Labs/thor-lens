package llm

import (
	"encoding/json"
	"reflect"
	"strings"
)

// answerSchema describes the Go value an answer is decoded into as a JSON
// schema: every field by its JSON name, and as required the fields without
// omitempty. A field's enum tag lists the only values it may have. The schema
// covers the kinds the answer types use; the one interface among them, the
// value of an action, is a text or a switch. An empty schema would say
// "anything", but llama.cpp long took it for an object, and with it the
// Ollama versions built on that.
func answerSchema(answer interface{}) json.RawMessage {
	encoded, _ := json.Marshal(typeSchema(reflect.TypeOf(answer)))
	return encoded
}

func typeSchema(t reflect.Type) map[string]interface{} {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return map[string]interface{}{}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]interface{}{"type": "string"}
	case reflect.Bool:
		return map[string]interface{}{"type": "boolean"}
	case reflect.Int, reflect.Int64:
		return map[string]interface{}{"type": "integer"}
	case reflect.Float64:
		return map[string]interface{}{"type": "number"}
	case reflect.Slice:
		return map[string]interface{}{"type": "array", "items": typeSchema(t.Elem())}
	case reflect.Map:
		return map[string]interface{}{"type": "object"}
	case reflect.Struct:
		properties := map[string]interface{}{}
		required := []string{}
		for i := range t.NumField() {
			field := t.Field(i)
			name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !field.IsExported() || name == "" || name == "-" {
				continue
			}
			property := typeSchema(field.Type)
			if values := field.Tag.Get("enum"); values != "" {
				property["enum"] = strings.Split(values, ",")
			}
			properties[name] = property
			if options != "omitempty" {
				required = append(required, name)
			}
		}
		return map[string]interface{}{"type": "object", "properties": properties, "required": required}
	default:
		return map[string]interface{}{"anyOf": []interface{}{
			map[string]interface{}{"type": "string"},
			map[string]interface{}{"type": "boolean"},
		}}
	}
}
