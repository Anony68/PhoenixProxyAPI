package executor

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
)

var chatGPTWebSchemaAnnotations = map[string]bool{
	"$schema": true, "$id": true, "$comment": true, "title": true, "description": true,
	"default": true, "examples": true, "deprecated": true, "readOnly": true, "writeOnly": true,
	"format": true, "strict": true,
}

var chatGPTWebSchemaKeywords = map[string]bool{
	"type": true, "properties": true, "required": true, "additionalProperties": true,
	"items": true, "enum": true, "const": true, "minimum": true, "maximum": true,
	"exclusiveMinimum": true, "exclusiveMaximum": true, "minLength": true, "maxLength": true,
	"minItems": true, "maxItems": true, "uniqueItems": true, "pattern": true,
	"allOf": true, "anyOf": true, "oneOf": true, "not": true,
}

func chatGPTWebResponseSchema(doc *ojson.Doc, format sdktranslator.Format) string {
	if doc == nil {
		return ""
	}
	var schema ojson.Result
	if format == sdktranslator.FormatOpenAIResponse {
		if doc.Get("text.format.type").String() != "json_schema" {
			return ""
		}
		schema = doc.Get("text.format.schema")
	} else {
		if doc.Get("response_format.type").String() != "json_schema" {
			return ""
		}
		schema = doc.Get("response_format.json_schema.schema")
	}
	return strings.TrimSpace(schema.Raw)
}

func chatGPTWebToolSchemas(doc *ojson.Doc, format sdktranslator.Format) map[string]string {
	if doc == nil || !doc.Get("tools").IsArray() {
		return nil
	}
	out := make(map[string]string)
	for _, tool := range doc.Get("tools").Array() {
		name := tool.Get("function.name").String()
		schema := tool.Get("function.parameters")
		if format == sdktranslator.FormatOpenAIResponse {
			name = tool.Get("name").String()
			schema = tool.Get("parameters")
		}
		if name == "" {
			continue
		}
		rawSchema := strings.TrimSpace(schema.Raw)
		if rawSchema == "" {
			rawSchema = `{"type":"object"}`
		}
		out[name] = rawSchema
	}
	return out
}

// relaxChatGPTWebToolSchemas blanks tool schemas the local validator cannot check (keywords such
// as prefixItems or $ref that agent clients send). The tool stays callable; its arguments are then
// only required to be a JSON object, instead of the whole request failing with 400.
func relaxChatGPTWebToolSchemas(schemas map[string]string) {
	for name, raw := range schemas {
		if checkChatGPTWebSchemaDefinition(raw) != nil {
			schemas[name] = ""
		}
	}
}

func checkChatGPTWebSchemaDefinition(raw string) error {
	if raw == "" {
		return nil
	}
	if !ojson.Valid(raw) {
		return fmt.Errorf("invalid JSON Schema")
	}
	return checkChatGPTWebSchemaNode(ojson.Parse(raw))
}

func checkChatGPTWebSchemaNode(schema ojson.Result) error {
	if schema.Type == ojson.True || schema.Type == ojson.False {
		return nil
	}
	if !schema.IsObject() {
		return fmt.Errorf("JSON Schema must be an object or boolean")
	}
	var err error
	schema.ForEach(func(key, value ojson.Result) bool {
		name := key.String()
		if chatGPTWebSchemaAnnotations[name] {
			return true
		}
		if !chatGPTWebSchemaKeywords[name] {
			err = fmt.Errorf("unsupported JSON Schema keyword %q", name)
			return false
		}
		switch name {
		case "properties":
			value.ForEach(func(_, child ojson.Result) bool {
				if err = checkChatGPTWebSchemaNode(child); err != nil {
					return false
				}
				return true
			})
		case "items", "additionalProperties", "not":
			err = checkChatGPTWebSchemaNode(value)
		case "allOf", "anyOf", "oneOf":
			for _, child := range value.Array() {
				if err = checkChatGPTWebSchemaNode(child); err != nil {
					return false
				}
			}
		}
		return err == nil
	})
	return err
}

func validateChatGPTWebJSON(rawSchema string, value ojson.Result) bool {
	if rawSchema == "" {
		return true
	}
	return validateChatGPTWebSchemaValue(ojson.Parse(rawSchema), value)
}

func validateChatGPTWebSchemaValue(schema, value ojson.Result) bool {
	if schema.Type == ojson.True {
		return true
	}
	if schema.Type == ojson.False {
		return false
	}
	if !schema.IsObject() || !value.Exists() {
		return false
	}
	if typ := schema.Get("type"); typ.Exists() && !chatGPTWebSchemaTypeMatches(typ, value) {
		return false
	}
	if enum := schema.Get("enum"); enum.IsArray() {
		matched := false
		for _, candidate := range enum.Array() {
			if chatGPTWebJSONEqual(candidate, value) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if constant := schema.Get("const"); constant.Exists() && !chatGPTWebJSONEqual(constant, value) {
		return false
	}
	for _, child := range schema.Get("allOf").Array() {
		if !validateChatGPTWebSchemaValue(child, value) {
			return false
		}
	}
	if anyOf := schema.Get("anyOf"); anyOf.IsArray() {
		matched := false
		for _, child := range anyOf.Array() {
			matched = matched || validateChatGPTWebSchemaValue(child, value)
		}
		if !matched {
			return false
		}
	}
	if oneOf := schema.Get("oneOf"); oneOf.IsArray() {
		matches := 0
		for _, child := range oneOf.Array() {
			if validateChatGPTWebSchemaValue(child, value) {
				matches++
			}
		}
		if matches != 1 {
			return false
		}
	}
	if not := schema.Get("not"); not.Exists() && validateChatGPTWebSchemaValue(not, value) {
		return false
	}

	if value.IsObject() {
		for _, required := range schema.Get("required").Array() {
			if !chatGPTWebObjectField(value, required.String()).Exists() {
				return false
			}
		}
		properties := schema.Get("properties")
		additional := schema.Get("additionalProperties")
		valid := true
		value.ForEach(func(key, child ojson.Result) bool {
			propertySchema := chatGPTWebObjectField(properties, key.String())
			if propertySchema.Exists() {
				valid = validateChatGPTWebSchemaValue(propertySchema, child)
				return valid
			}
			if additional.Type == ojson.False {
				valid = false
				return false
			}
			if additional.IsObject() {
				valid = validateChatGPTWebSchemaValue(additional, child)
				return valid
			}
			return true
		})
		if !valid {
			return false
		}
	}
	if value.IsArray() {
		items := value.Array()
		if min := schema.Get("minItems").Int(); min > 0 && int64(len(items)) < min {
			return false
		}
		if max := schema.Get("maxItems"); max.Exists() && int64(len(items)) > max.Int() {
			return false
		}
		if schema.Get("uniqueItems").Bool() {
			for i := range items {
				for j := i + 1; j < len(items); j++ {
					if chatGPTWebJSONEqual(items[i], items[j]) {
						return false
					}
				}
			}
		}
		if itemSchema := schema.Get("items"); itemSchema.Exists() {
			for _, item := range items {
				if !validateChatGPTWebSchemaValue(itemSchema, item) {
					return false
				}
			}
		}
	}
	if value.Type == ojson.String {
		length := int64(utf8.RuneCountInString(value.String()))
		if min := schema.Get("minLength").Int(); min > 0 && length < min {
			return false
		}
		if max := schema.Get("maxLength"); max.Exists() && length > max.Int() {
			return false
		}
		if pattern := schema.Get("pattern").String(); pattern != "" {
			matched, err := regexp.MatchString(pattern, value.String())
			if err != nil || !matched {
				return false
			}
		}
	}
	if value.Type == ojson.Number {
		number := value.Float()
		if min := schema.Get("minimum"); min.Exists() && number < min.Float() {
			return false
		}
		if max := schema.Get("maximum"); max.Exists() && number > max.Float() {
			return false
		}
		if min := schema.Get("exclusiveMinimum"); min.Exists() && min.Type == ojson.Number && number <= min.Float() {
			return false
		}
		if max := schema.Get("exclusiveMaximum"); max.Exists() && max.Type == ojson.Number && number >= max.Float() {
			return false
		}
	}
	return true
}

func chatGPTWebSchemaTypeMatches(typ, value ojson.Result) bool {
	if typ.Type == ojson.String {
		return chatGPTWebSchemaSingleTypeMatches(typ.String(), value)
	}
	for _, candidate := range typ.Array() {
		if chatGPTWebSchemaSingleTypeMatches(candidate.String(), value) {
			return true
		}
	}
	return false
}

func chatGPTWebSchemaSingleTypeMatches(typ string, value ojson.Result) bool {
	switch typ {
	case "object":
		return value.IsObject()
	case "array":
		return value.IsArray()
	case "string":
		return value.Type == ojson.String
	case "number":
		return value.Type == ojson.Number
	case "integer":
		return value.Type == ojson.Number && math.Trunc(value.Float()) == value.Float()
	case "boolean":
		return value.Type == ojson.True || value.Type == ojson.False
	case "null":
		return value.Type == ojson.Null
	default:
		return false
	}
}

func chatGPTWebObjectField(object ojson.Result, name string) ojson.Result {
	var found ojson.Result
	if !object.IsObject() {
		return found
	}
	object.ForEach(func(key, value ojson.Result) bool {
		if key.String() == name {
			found = value
			return false
		}
		return true
	})
	return found
}

func chatGPTWebJSONEqual(left, right ojson.Result) bool {
	if left.Type == ojson.Number && right.Type == ojson.Number {
		return left.Float() == right.Float()
	}
	if left.Type != right.Type {
		return false
	}
	switch left.Type {
	case ojson.String:
		return left.String() == right.String()
	case ojson.True, ojson.False:
		return left.Bool() == right.Bool()
	case ojson.Null:
		return true
	default:
		return left.Raw == right.Raw
	}
}
