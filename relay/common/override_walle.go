package common

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/moonshotai/walle"
)

// canonicalizeWalleToolSchemas is an opt-in channel operation. The upstream
// still receives the caller's selection and the model generates the arguments.
func canonicalizeWalleToolSchemas(doc *ojson.Doc) error {
	tools := doc.Get("tools")
	if !tools.IsArray() {
		return nil
	}
	for index, tool := range tools.Array() {
		if tool.Get("type").String() != "function" {
			continue
		}
		parameters := tool.Get("function.parameters")
		if !parameters.Exists() || parameters.Raw == "null" {
			continue
		}

		schema, err := walle.ParseSchema(parameters.Raw)
		if err == nil {
			err = schema.Validate(walle.WithValidateLevel(walle.ValidateLevelLite))
		}
		if err != nil {
			return &ParamOverrideReturnError{
				Message:    fmt.Sprintf("Tool parameters at index %d are not supported by the Walle schema profile", index),
				StatusCode: http.StatusBadRequest,
				Code:       "walle_invalid_tool_schema",
				SkipRetry:  true,
			}
		}
		// Walle emits warnings for recoverable contradictions when it has a
		// canonical schema. Those warnings do not make that schema invalid.
		canonical, _ := schema.Canonical()
		if !json.Valid([]byte(canonical)) {
			return fmt.Errorf("Walle did not produce a canonical tool schema at index %d", index)
		}
		if walleSchemaJSONEqual(parameters.Raw, canonical) {
			continue
		}
		if err := doc.SetRaw(fmt.Sprintf("tools.%d.function.parameters", index), canonical); err != nil {
			return err
		}
	}
	return nil
}

// Compare decoded JSON without relying on field order or converting numbers to
// float64. When the schema is unchanged, leave its original serialization intact.
func walleSchemaJSONEqual(left, right string) bool {
	if left == right {
		return true
	}
	decode := func(data string) (any, error) {
		decoder := json.NewDecoder(strings.NewReader(data))
		decoder.UseNumber()
		var value any
		err := decoder.Decode(&value)
		return value, err
	}
	a, leftErr := decode(left)
	b, rightErr := decode(right)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(a, b)
}
