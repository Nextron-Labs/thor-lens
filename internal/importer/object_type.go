package importer

import (
	"encoding/json"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// readObjectType returns the type of a reportable object as decoding it into
// timeline.ObjectHeader reads it: the value of the key "type" in any ASCII
// case, the last one when the key repeats, empty when it is missing or null,
// and the decoding error when the object is not a JSON object or a type is
// neither a string nor null. It reads the type from the object's decoded
// fields, which its handlers read too, and decodes the object into the
// header only when the fields cannot tell.
func readObjectType(object *types.Object) (string, error) {
	if objectType, ok := decodedObjectType(object); ok {
		return objectType, nil
	}
	var header timeline.ObjectHeader
	if err := json.Unmarshal(object.Raw(), &header); err != nil {
		return "", err
	}
	return header.Type, nil
}

// decodedObjectType reads the type from the object's decoded fields. The
// fields keep the last value of a repeated key, so they cannot tell the
// header's type when the key is spelled in two cases, when its last value is
// null while an earlier one may be a string, or when the text may hold a type
// that is neither a string nor null. decodedObjectType reports false then.
func decodedObjectType(object *types.Object) (string, bool) {
	fields := object.Fields()
	if fields == nil {
		return "", false
	}
	var value interface{}
	keys := 0
	for key, field := range fields {
		if len(key) == len("type") && strings.EqualFold(key, "type") {
			keys++
			value = field
		}
	}
	if keys == 0 {
		return "", true
	}
	objectType, isString := value.(string)
	if keys > 1 || !isString || mayHoldNonStringJSONMember(string(object.Raw()), "type") {
		return "", false
	}
	return objectType, true
}
